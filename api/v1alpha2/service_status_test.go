// MIT License
//
// Copyright (c) 2026 Advanced Micro Devices, Inc.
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

package v1alpha2_test

import (
	"testing"

	apiservervalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

// Every status the reconcile framework derives must map to a value the
// AIMService status enum accepts, or the API server rejects the status update
// and the service keeps its previous status and conditions.
func TestServiceStatusAcceptsEveryFrameworkStatus(t *testing.T) {
	validator, _, err := apiservervalidation.NewSchemaValidator(generatedServiceSchemaProps(t, "v1alpha2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []constants.AIMStatus{
		constants.AIMStatusPending,
		constants.AIMStatusProgressing,
		constants.AIMStatusReady,
		constants.AIMStatusDegraded,
		constants.AIMStatusNotAvailable,
		constants.AIMStatusFailed,
	} {
		t.Run(string(status), func(t *testing.T) {
			service := &aimv1alpha2.AIMService{
				TypeMeta:   metav1.TypeMeta{APIVersion: aimv1alpha2.GroupVersion.String(), Kind: "AIMService"},
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec:       aimv1alpha1.AIMServiceSpec{Profile: &aimv1alpha1.AIMServiceProfileConfig{Name: "qwen"}},
			}
			service.Status.SetStatus(string(status))
			obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(service)
			if err != nil {
				t.Fatal(err)
			}
			if errs := apiservervalidation.ValidateCustomResource(nil, obj, validator); len(errs) != 0 {
				t.Errorf("framework status %s sets status.status %q, which the CRD rejects: %v",
					status, service.Status.Status, errs)
			}
		})
	}
}
