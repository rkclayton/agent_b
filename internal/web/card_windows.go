package web

import (
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func platformCard(f *cardFacts) {
	f.Memory = totalRAM()
	if cpu, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		f.Processor, _, _ = cpu.GetStringValue("ProcessorNameString")
		cpu.Close()
	}
	for i := 0; i < 32; i++ {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, fmt.Sprintf(`SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\%04d`, i), registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, _ := k.GetStringValue("DriverDesc")
		vram, _, _ := k.GetIntegerValue("HardwareInformation.qwMemorySize")
		k.Close()
		if name != "" && (f.Graphics == "" || int64(vram) > f.VRAM) {
			f.Graphics = name
			f.VRAM = max(int64(vram), 0)
		}
	}
}
func cardDisk(path string) uint64 {
	p, err := windows.UTF16PtrFromString(path)
	var free uint64
	if err != nil || windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0
	}
	return free >> 30 << 30
}
