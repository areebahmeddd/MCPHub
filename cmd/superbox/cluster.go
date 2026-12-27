package main

import (
	"github.com/spf13/pflag"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

type clusterFlags struct{ kubeconfig, context, namespace string }

func (f *clusterFlags) register(flags *pflag.FlagSet) {
	flags.StringVar(&f.kubeconfig, "kubeconfig", "", "path to the kubeconfig file")
	flags.StringVar(&f.context, "context", "", "kubeconfig context")
	flags.StringVarP(&f.namespace, "namespace", "n", "", "namespace of the pod")
}

func (f *clusterFlags) load() (config *rest.Config, namespace string, err error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = f.kubeconfig
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: f.context})
	if config, err = loader.ClientConfig(); err != nil {
		return nil, "", err
	}
	if namespace = f.namespace; namespace == "" {
		namespace, _, err = loader.Namespace()
	}
	return config, namespace, err
}
