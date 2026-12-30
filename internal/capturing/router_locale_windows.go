//go:build windows

package capturing

import "golang.org/x/sys/windows/registry"

func localCaptureRegion() captureRegion {
	region := defaultCaptureRegion
	key, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\International`, registry.QUERY_VALUE)
	if err != nil {
		return region
	}
	defer key.Close()
	if v, _, err := key.GetStringValue("sDecimal"); err == nil && v != "" {
		region.decimal = v
	}
	if v, _, err := key.GetStringValue("sThousand"); err == nil {
		region.group = v
	}
	switch order, _, _ := key.GetStringValue("iDate"); order {
	case "1":
		region.dateOrder = "dmy"
	case "2":
		region.dateOrder = "ymd"
	}
	return region
}
