// MIT License
//
// Copyright (c) 2025 Advanced Micro Devices, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package utils

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const keychainTestNamespace = "aim-system"

func makeDockerConfigSecret(secretName, registry, username, password string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: keychainTestNamespace},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			corev1.DockerConfigJsonKey: fmt.Appendf(nil,
				`{"auths":{%q:{"username":%q,"password":%q}}}`, registry, username, password),
		},
	}
}

func resolveRegistryAuth(t *testing.T, keychain authn.Keychain, registry string) authn.Authenticator {
	t.Helper()
	reg, err := name.NewRegistry(registry)
	if err != nil {
		t.Fatalf("parse registry %q: %v", registry, err)
	}
	auth, err := keychain.Resolve(reg)
	if err != nil {
		t.Fatalf("resolve credentials for %q: %v", registry, err)
	}
	return auth
}

func TestBuildKeychain_pullSecretMatchesRegistry(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	clientset := fake.NewClientset(makeDockerConfigSecret("ghcr-pull-secret", "ghcr.io", "robot", "s3cret"))

	keychain, err := BuildKeychain(context.Background(), clientset, keychainTestNamespace,
		[]corev1.LocalObjectReference{{Name: "ghcr-pull-secret"}})
	if err != nil {
		t.Fatalf("BuildKeychain: %v", err)
	}

	config, err := resolveRegistryAuth(t, keychain, "ghcr.io").Authorization()
	if err != nil {
		t.Fatalf("read authorization: %v", err)
	}
	if config.Username != "robot" || config.Password != "s3cret" {
		t.Errorf("got username %q password %q, want the pull secret's robot/s3cret", config.Username, config.Password)
	}
}

// An image reference whose host merely contains ".azurecr.io" must not make the operator
// obtain an Azure AD token. The Azure environment variables below point the AD endpoint at
// a local server, so any token request from a credential helper is observable.
func TestBuildKeychain_lookalikeACRHostGetsNoAzureToken(t *testing.T) {
	var azureTokenRequests atomic.Int32
	activeDirectory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		azureTokenRequests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(activeDirectory.Close)

	environmentFile := filepath.Join(t.TempDir(), "azure-environment.json")
	environment := fmt.Sprintf(`{"name":"AzureStackCloud","activeDirectoryEndpoint":%q,"resourceManagerEndpoint":"https://management.example.com/"}`,
		activeDirectory.URL+"/")
	if err := os.WriteFile(environmentFile, []byte(environment), 0o600); err != nil {
		t.Fatalf("write Azure environment file: %v", err)
	}
	t.Setenv("AZURE_ENVIRONMENT", "AZURESTACKCLOUD")
	t.Setenv("AZURE_ENVIRONMENT_FILEPATH", environmentFile)
	t.Setenv("AZURE_TENANT_ID", "00000000-0000-0000-0000-000000000000")
	t.Setenv("AZURE_CLIENT_ID", "operator-identity")
	t.Setenv("AZURE_CLIENT_SECRET", "operator-secret")
	t.Setenv("DOCKER_CONFIG", t.TempDir())

	clientset := fake.NewClientset(makeDockerConfigSecret("ghcr-pull-secret", "ghcr.io", "robot", "s3cret"))
	keychain, err := BuildKeychain(context.Background(), clientset, keychainTestNamespace,
		[]corev1.LocalObjectReference{{Name: "ghcr-pull-secret"}})
	if err != nil {
		t.Fatalf("BuildKeychain: %v", err)
	}

	auth := resolveRegistryAuth(t, keychain, "myregistry.azurecr.io.attacker.example")
	if auth != authn.Anonymous {
		t.Errorf("got %T credentials for a lookalike ACR host, want anonymous", auth)
	}
	if got := azureTokenRequests.Load(); got != 0 {
		t.Errorf("keychain sent %d Azure AD token request(s) for a lookalike ACR host, want none", got)
	}
}
