package hostplatform

import "testing"

func TestTheCpuNameIsTheFirstOneTheKernelStates3cs(t *testing.T) {
	for body, want := range map[string]string{
		"processor\t: 0\nvendor_id\t: AuthenticAMD\ncpu family\t: 25\nmodel name\t: AMD Ryzen 7 5800X3D 8-Core Processor\n": "AMD Ryzen 7 5800X3D 8-Core Processor",
		"Processor\t: ARMv7 Processor rev 5 (v7l)\nBogoMIPS\t: 48.00\n":                                                      "ARMv7 Processor rev 5 (v7l)",
		"model name\t: \nProcessor\t: fallback\n":                                                                            "fallback",
		"cpu model\t: something else\n": "",
		"": "",
	} {
		if got := cpuName(body); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
}

func TestOSReleaseIsAListedNameAndANumber3cs(t *testing.T) {
	for body, want := range map[string]string{
		"ID=ubuntu\nVERSION_ID=\"24.04\"\n":         "ubuntu 24.04",
		"NAME=x\nID=\"fedora\"\nVERSION_ID=41\n":    "fedora 41",
		"ID=arch\n":                                 "arch",
		"ID=a-private-build\nVERSION_ID=\"3.1\"\n":  "linux 3.1",
		"ID=debian\nVERSION_ID=\"host studio 1\"\n": "debian",
		"": "linux",
	} {
		if got := osRelease(body); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
}
