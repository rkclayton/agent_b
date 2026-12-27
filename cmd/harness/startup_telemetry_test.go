package main

import "testing"

func TestPortableTelemetryRequiresPublisherBuild(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			if portableTelemetryRelease(platform, "") || portableTelemetryRelease(platform, "test") {
				t.Fatal("a development or test build was admitted to live telemetry")
			}
			if got, want := portableTelemetryRelease(platform, "1"), platform != "windows"; got != want {
				t.Fatalf("portable release admission = %v, want %v", got, want)
			}
		})
	}
}
