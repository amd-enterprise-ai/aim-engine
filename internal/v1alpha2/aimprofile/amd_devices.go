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

package aimprofile

import (
	"sort"
	"strings"
)

// amdGPUModelsByDeviceID maps the PCI device IDs that the AMD GPU DRA driver
// publishes, lower-case and without the 0x prefix, to the accelerator model
// names profiles use. DRA nodes match a profile with a GPU model only through
// the device IDs listed here. Device-plugin nodes don't use it: the
// AcceleratorDetector labels those with model names.
var amdGPUModelsByDeviceID = map[string]string{
	// AMD Instinct
	"738c": "MI100",
	"738e": "MI100",
	"7408": "MI250X",
	"740c": "MI250X", // MI250/MI250X
	"740f": "MI210",
	"7410": "MI210", // MI210 VF
	"74a0": "MI300A",
	"74a1": "MI300X",
	"74a2": "MI308X",
	"74a5": "MI325X",
	"74a8": "MI308X", // MI308X HF
	"74a9": "MI300X", // MI300X HF
	"74b5": "MI300X", // MI300X VF
	"74b6": "MI308X",
	"74b9": "MI325X", // MI325X VF
	"74bd": "MI300X", // MI300X HF
	"75a0": "MI350X",
	"75a3": "MI355X",
	"75b0": "MI350X", // MI350X VF
	"75b3": "MI355X", // MI355X VF
	"75a8": "MI350P",
	"75b8": "MI350P", // MI350P VF
	// AMD Radeon Pro
	"7460": "V710",
	"7461": "V710", // Radeon Pro V710 MxGPU
	"7448": "W7900",
	"744a": "W7900", // W7900 Dual Slot
	"744b": "W7900", // W7900D
	"7449": "W7800", // W7800 48GB
	"745e": "W7800",
	"73a2": "W6900X",
	"73a3": "W6800",  // W6800 GL-XL
	"73ab": "W6800X", // W6800X / W6800X Duo
	"73a1": "V620",
	"73ae": "V620",  // Radeon Pro V620 MxGPU
	"7551": "R9700", // AI PRO R9700 / R9700S / R9600D
	// AMD Radeon
	"7550": "RX9070", // RX 9070 / 9070 XT
	"744c": "RX7900", // RX 7900 XT / 7900 XTX / 7900 GRE / 7900M
	"73af": "RX6900",
	"73bf": "RX6800", // RX 6800 / 6800 XT / 6900 XT
}

// amdGPUDeviceIDsForModel returns the sorted PCI device IDs of an accelerator
// model, or nil when none are known.
func amdGPUDeviceIDsForModel(model string) []string {
	model = strings.ToUpper(strings.TrimSpace(model))
	var ids []string
	for id, m := range amdGPUModelsByDeviceID {
		if m == model {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
