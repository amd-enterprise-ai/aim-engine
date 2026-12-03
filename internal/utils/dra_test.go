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

package utils

import (
	"errors"
	"testing"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

func TestAMDGPUExtendedResourceClassPredicate(t *testing.T) {
	class := func(extendedResourceName string) *resourcev1.DeviceClass {
		c := &resourcev1.DeviceClass{}
		if extendedResourceName != "" {
			c.Spec.ExtendedResourceName = ptr.To(extendedResourceName)
		}
		return c
	}
	p := AMDGPUExtendedResourceClassPredicate()

	if !p.Create(event.CreateEvent{Object: class(constants.AMDGPUResourceName)}) {
		t.Error("creating a class that maps amd.com/gpu is filtered out")
	}
	if p.Create(event.CreateEvent{Object: class("nvidia.com/gpu")}) || p.Create(event.CreateEvent{Object: class("")}) {
		t.Error("creating a class that doesn't map amd.com/gpu passes")
	}
	if !p.Update(event.UpdateEvent{ObjectOld: class(constants.AMDGPUResourceName), ObjectNew: class("")}) {
		t.Error("removing the amd.com/gpu mapping is filtered out")
	}
	if !p.Update(event.UpdateEvent{ObjectOld: class(""), ObjectNew: class(constants.AMDGPUResourceName)}) {
		t.Error("adding the amd.com/gpu mapping is filtered out")
	}
	if p.Update(event.UpdateEvent{ObjectOld: class(""), ObjectNew: class("")}) {
		t.Error("updating a class that never maps amd.com/gpu passes")
	}
	if !p.Delete(event.DeleteEvent{Object: class(constants.AMDGPUResourceName)}) {
		t.Error("deleting a class that maps amd.com/gpu is filtered out")
	}
}

type groupVersionDiscovery struct {
	discovery.ServerResourcesInterface
	err error
}

func (d groupVersionDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	if d.err != nil {
		return nil, d.err
	}
	return &metav1.APIResourceList{GroupVersion: groupVersion}, nil
}

func TestDRAAPIServed(t *testing.T) {
	unavailable := errors.New("connection refused")
	for _, tc := range []struct {
		name       string
		err        error
		wantServed bool
		wantErr    error
	}{
		{name: "served", wantServed: true},
		{name: "not served", err: apierrors.NewNotFound(schema.GroupResource{}, "")},
		{name: "discovery fails", err: unavailable, wantErr: unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			served, err := DRAAPIServed(groupVersionDiscovery{err: tc.err})
			if served != tc.wantServed || !errors.Is(err, tc.wantErr) || (err == nil) != (tc.wantErr == nil) {
				t.Errorf("DRAAPIServed() = %v, %v; want %v, %v", served, err, tc.wantServed, tc.wantErr)
			}
		})
	}
}
