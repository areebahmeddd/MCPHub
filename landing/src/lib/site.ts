export { version as VERSION } from "../../package.json";

export const TITLE = "superbox: proof that your AI agent's sandbox holds";

export const DESCRIPTION =
  "superbox tests your AI agent's sandbox by trying to get out of it, so that what the agent touches can demand proof. For Docker, Podman and Kubernetes.";

export const REPO = "https://github.com/areebahmeddd/superbox";

const FILES = `${REPO}/blob/main`;

export const LINKS = {
  cluster: `${REPO}#run-it-in-a-cluster`,
  platforms: `${REPO}#where-it-works`,
  docs: `${REPO}#documentation`,
  releases: `${REPO}/releases`,

  examples: `${FILES}/examples/README.md`,
  kubernetesRule: `${FILES}/examples/kubernetes-api.yaml`,
  agentgatewayRule: `${FILES}/examples/agentgateway.yaml`,
  openbaoRule: `${FILES}/examples/openbao.sh`,
  openshell: `${FILES}/examples/README.md#openshell`,

  rollout: `${FILES}/docs/guide/ROLLOUT.md`,
  operations: `${FILES}/docs/guide/OPERATIONS.md`,
  networkPlugins: `${FILES}/docs/guide/OPERATIONS.md#network-plugins`,
  reference: `${FILES}/docs/guide/REFERENCE.md`,
  networkChecks: `${FILES}/docs/guide/REFERENCE.md#network-checks`,
  boxPolicy: `${FILES}/docs/guide/REFERENCE.md#boxpolicy`,

  architecture: `${FILES}/docs/spec/ARCHITECTURE.md`,
  threatModel: `${FILES}/docs/spec/THREAT-MODEL.md`,

  contributing: `${FILES}/CONTRIBUTING.md`,
  securityReview: `${FILES}/docs/dev/SECURITY-REVIEW.md`,
  security: `${FILES}/SECURITY.md`,
  verify: `${FILES}/SECURITY.md#verifying-a-release`,
  license: `${FILES}/LICENSE`,

  whitepaper: "https://areeb.dev/superbox-whitepaper.pdf",
  sponsor: "https://github.com/sponsors/areebahmeddd",
  author: "https://areeb.dev",
};
