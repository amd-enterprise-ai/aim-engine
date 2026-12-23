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

package controllerutils

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFindLatestEventByReasonsOrdersSchedulerEvents(t *testing.T) {
	cordoned := metav1.NewTime(time.Unix(1000, 0))
	full := metav1.NewTime(time.Unix(2000, 0))
	tests := []struct {
		name   string
		events []corev1.Event
	}{
		{
			name: "events.k8s.io events without lastTimestamp",
			events: []corev1.Event{
				{Reason: "FailedScheduling", Message: "1 node(s) were unschedulable", EventTime: metav1.NewMicroTime(cordoned.Time)},
				{Reason: "FailedScheduling", Message: "1 Insufficient amd.com/gpu", EventTime: metav1.NewMicroTime(full.Time)},
			},
		},
		{
			name: "a repeated event records its last occurrence in the series",
			events: []corev1.Event{
				{Reason: "FailedScheduling", Message: "1 node(s) were unschedulable", EventTime: metav1.NewMicroTime(cordoned.Time)},
				{
					Reason: "FailedScheduling", Message: "1 Insufficient amd.com/gpu", EventTime: metav1.NewMicroTime(time.Unix(500, 0)),
					Series: &corev1.EventSeries{Count: 4, LastObservedTime: metav1.NewMicroTime(full.Time)},
				},
			},
		},
		{
			name: "core events",
			events: []corev1.Event{
				{Reason: "FailedScheduling", Message: "1 Insufficient amd.com/gpu", LastTimestamp: full},
				{Reason: "FailedScheduling", Message: "1 node(s) were unschedulable", LastTimestamp: cordoned},
				{Reason: "Pulling", Message: "pulling image", LastTimestamp: metav1.NewTime(time.Unix(3000, 0))},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findLatestEventByReasons(tt.events, pendingPodEventReasons)
			if got == nil || got.Message != "1 Insufficient amd.com/gpu" {
				t.Errorf("findLatestEventByReasons() = %v, want the event from after the uncordon", got)
			}
		})
	}
}
