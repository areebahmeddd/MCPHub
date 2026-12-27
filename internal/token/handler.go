package token

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
)

const (
	grantExchange    = "urn:ietf:params:oauth:grant-type:token-exchange"
	grantCredentials = "client_credentials"

	typeJWT         = "urn:ietf:params:oauth:token-type:jwt"
	typeAccessToken = "urn:ietf:params:oauth:token-type:access_token"

	assertionJWT    = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	assertionSPIFFE = "urn:ietf:params:oauth:client-assertion-type:jwt-spiffe"

	maxBody = 16 << 10
)

func (i *Issuer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", i.serveToken)
	mux.HandleFunc("GET /.well-known/openid-configuration", i.serveDiscovery)
	mux.HandleFunc("GET /keys", i.serveKeys)
	mux.HandleFunc("GET /evidence-keys.pem", i.serveEvidenceKeys)
	return mux
}

// serveToken accepts a token exchange (RFC 8693) or client credentials with a JWT assertion
// (RFC 7523). Both present one token that identifies the box.
func (i *Issuer) serveToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "the form could not be read")
		return
	}

	// PostForm leaves out the query string, where tokens end up in logs.
	form := r.PostForm
	for _, values := range form {
		if len(values) > 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "a parameter is repeated")
			return
		}
	}

	var raw, clientID, issuedType string
	badCaller, badCode := http.StatusBadRequest, "invalid_request" // RFC 8693, section 2.2.2
	switch form.Get("grant_type") {
	case grantExchange:
		if form.Get("subject_token_type") != typeJWT || form.Has("actor_token") {
			writeError(w, http.StatusBadRequest, "invalid_request", "subject_token must be a JWT and actor_token is not supported")
			return
		}
		requested := cmp.Or(form.Get("requested_token_type"), typeAccessToken)
		if requested != typeAccessToken && requested != typeJWT {
			writeError(w, http.StatusBadRequest, "invalid_request", "requested_token_type is not supported")
			return
		}
		raw, issuedType = form.Get("subject_token"), requested
	case grantCredentials:
		if t := form.Get("client_assertion_type"); t != assertionJWT && t != assertionSPIFFE {
			writeError(w, http.StatusBadRequest, "invalid_request", "client_assertion_type is not supported")
			return
		}
		raw, clientID = form.Get("client_assertion"), form.Get("client_id")
		badCaller, badCode = http.StatusUnauthorized, "invalid_client"
	case "":
		writeError(w, http.StatusBadRequest, "invalid_request", "grant_type is missing")
		return
	default:
		writeError(w, http.StatusBadRequest, "unsupported_grant_type", "use token exchange or client credentials")
		return
	}

	if raw == "" || form.Get("audience") == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "send one token and one audience")
		return
	}

	if form.Get("scope") != "" {
		writeError(w, http.StatusBadRequest, "invalid_scope", "scopes are not supported")
		return
	}

	out, err := i.issue(r.Context(), raw, clientID, form.Get("audience"))
	// The box is not told which wall failed. That would tell it where to push.
	switch {
	case errors.Is(err, errCaller):
		slog.WarnContext(r.Context(), "caller rejected", "reason", err)
		writeError(w, badCaller, badCode, errCaller.Error())
	case errors.Is(err, errNotABox):
		writeError(w, badCaller, badCode, errNotABox.Error())
	case errors.Is(err, errAudience):
		writeError(w, http.StatusBadRequest, "invalid_target", errAudience.Error())
	case errors.Is(err, errUnproved):
		writeError(w, http.StatusBadRequest, "invalid_target", errUnproved.Error())
	case err != nil:
		requests.WithLabelValues("", decisionError).Inc()
		slog.ErrorContext(r.Context(), "cannot issue token", "error", err)
		writeError(w, http.StatusInternalServerError, "server_error", "try again later")
	default:
		writeJSON(w, http.StatusOK, tokenResponse{
			AccessToken: out.token,
			IssuedType:  issuedType,
			Type:        "Bearer",
			ExpiresIn:   int64(out.expires.Seconds()),
		})
	}
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	IssuedType  string `json:"issued_token_type,omitempty"`
	Type        string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (i *Issuer) serveDiscovery(w http.ResponseWriter, _ *http.Request) {
	base := strings.TrimSuffix(i.URL, "/")
	methods := []string{"none"}
	if i.Authenticator.SPIFFE != nil {
		methods = append(methods, "spiffe_jwt")
	}
	allowCaching(w)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                i.URL,
		"token_endpoint":                        base + "/token",
		"jwks_uri":                              base + "/keys",
		"response_types_supported":              []string{"id_token"},
		"grant_types_supported":                 []string{grantExchange, grantCredentials},
		"token_endpoint_auth_methods_supported": methods,
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{string(algorithm)},
	})
}

func (i *Issuer) serveKeys(w http.ResponseWriter, r *http.Request) {
	set, err := i.jwks()
	if err != nil {
		fail(w, r, err)
		return
	}
	allowCaching(w)
	writeJSON(w, http.StatusOK, set)
}

func (i *Issuer) serveEvidenceKeys(w http.ResponseWriter, r *http.Request) {
	pem, err := i.Keys.Ring().EvidencePEM()
	if err != nil {
		fail(w, r, err)
		return
	}
	allowCaching(w)
	w.Header().Set("Content-Type", "application/x-pem-file")
	_, _ = w.Write(pem)
}

// allowCaching sets a limit well below the hour for which a new key is published before it signs.
// Some CDNs keep an answer without one for a day.
func allowCaching(w http.ResponseWriter) { w.Header().Set("Cache-Control", "public, max-age=300") }

func fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "request failed", "path", r.URL.Path, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
