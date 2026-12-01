package kube

import (
	"fmt"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func BuildConfig(kubeconfigPath string, contextName string) (*rest.Config, error) {
	kubeconfigPath = strings.TrimSpace(kubeconfigPath)
	contextName = strings.TrimSpace(contextName)
	if kubeconfigPath != "" || contextName != "" {
		return buildKubeconfig(kubeconfigPath, contextName)
	}

	inClusterConfig, inClusterErr := rest.InClusterConfig()
	if inClusterErr == nil {
		return inClusterConfig, nil
	}

	kubeconfig, kubeconfigErr := buildKubeconfig("", "")
	if kubeconfigErr != nil {
		return nil, fmt.Errorf("build Kubernetes config: in-cluster config failed: %v; kubeconfig failed: %w", inClusterErr, kubeconfigErr)
	}
	return kubeconfig, nil
}

func buildKubeconfig(kubeconfigPath string, contextName string) (*rest.Config, error) {
	config, err := clientConfig(kubeconfigPath, contextName).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("build kubeconfig: %w", err)
	}
	return config, nil
}

// ContextNamespace returns the namespace of the selected kubeconfig context,
// as kubectl would use it: "default" when the context names none, and the
// Pod's own namespace when running in a cluster without a kubeconfig.
func ContextNamespace(kubeconfigPath string, contextName string) (string, error) {
	namespace, _, err := clientConfig(strings.TrimSpace(kubeconfigPath), strings.TrimSpace(contextName)).Namespace()
	if err != nil {
		return "", fmt.Errorf("read kubeconfig namespace: %w", err)
	}
	return namespace, nil
}

func clientConfig(kubeconfigPath string, contextName string) clientcmd.ClientConfig {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfigPath != "" {
		loadingRules.ExplicitPath = kubeconfigPath
	}

	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
}

// Contexts returns the kubeconfig's current context and the names of all its
// contexts.
func Contexts(kubeconfigPath string) (current string, names map[string]bool, err error) {
	raw, err := clientConfig(strings.TrimSpace(kubeconfigPath), "").RawConfig()
	if err != nil {
		return "", nil, fmt.Errorf("read kubeconfig contexts: %w", err)
	}
	names = make(map[string]bool, len(raw.Contexts))
	for name := range raw.Contexts {
		names[name] = true
	}
	return raw.CurrentContext, names, nil
}

// InCluster reports whether BuildConfig, given no kubeconfig path and no
// context, would use the Pod's ServiceAccount.
func InCluster() bool {
	_, err := rest.InClusterConfig()
	return err == nil
}
