package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// On Windows there's no sh for the probe and no /proc: this machine is read
// from the system's own calls, and written out in the lite probe's shape
// (/proc/stat's lines, meminfo's, df's…) so parseSample takes it as it
// takes Linux's.
//
// Windows has no load average: the load is left at 0, and the app's Vitals
// leaves the Load meter out for a Windows machine. How busy it is shows in
// the CPU.

// nativeLite is whether this machine can be read without the probe.
func nativeLite() bool { return true }

// nativeSections is a round of the lite probe, read here.
func nativeSections() map[string][]string {
	host, _ := os.Hostname()
	v := windows.RtlGetVersion()
	kernel := fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	sec := map[string][]string{
		"os":        {"windows"},
		"host":      {host, kernel, unameArch()},
		"release":   {windowsRelease(v.BuildNumber)},
		"stat":      cpuLines(),
		"loadavg":   {"0.00 0.00 0.00"},
		"meminfo":   memLines(),
		"uptime":    {strconv.FormatFloat(windows.DurationSinceBoot().Seconds(), 'f', 2, 64) + " 0"},
		"netdev":    netLines(),
		"diskstats": diskIOLines(),
		"df":        driveLines(),
	}
	return sec
}

// windowsRelease is "Windows 11 Pro 25H2". The registry still says
// Windows 10 on 11 (build 22000 on): its name is put right.
func windowsRelease(build uint32) string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows"
	}
	defer k.Close()
	name, _, _ := k.GetStringValue("ProductName")
	if name == "" {
		name = "Windows"
	}
	if build >= 22000 {
		name = strings.Replace(name, "Windows 10", "Windows 11", 1)
	}
	if dv, _, err := k.GetStringValue("DisplayVersion"); err == nil && dv != "" {
		name += " " + dv
	}
	return name
}

// processorTimes is SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION: a core's
// times so far, in 100 ns. Kernel time includes idle, DPC and interrupt
// time.
type processorTimes struct {
	Idle, Kernel, User, DPC, Interrupt int64
	InterruptCount                     uint32
	_                                  uint32
}

// cpuLines is /proc/stat's cpu lines: all cores, then each, in clock ticks
// (hundredths of a second). Only the cores of the processor group this runs
// in are counted: all of them below 64.
func cpuLines() []string {
	buf := make([]processorTimes, 256)
	var n uint32
	if windows.NtQuerySystemInformation(windows.SystemProcessorPerformanceInformation, unsafe.Pointer(&buf[0]),
		uint32(len(buf))*uint32(unsafe.Sizeof(buf[0])), &n) != nil {
		return nil
	}
	cores := buf[:n/uint32(unsafe.Sizeof(buf[0]))]
	line := func(name string, user, system, idle, irq, softirq int64) string {
		t := func(v int64) string { return strconv.FormatInt(max(0, v)/100000, 10) } // 100 ns to 10 ms
		return name + " " + t(user) + " 0 " + t(system) + " " + t(idle) + " 0 " + t(irq) + " " + t(softirq) + " 0"
	}
	var all processorTimes
	var lines []string
	for i, c := range cores {
		all.Idle, all.Kernel, all.User, all.DPC, all.Interrupt = all.Idle+c.Idle, all.Kernel+c.Kernel, all.User+c.User, all.DPC+c.DPC, all.Interrupt+c.Interrupt
		lines = append(lines, line("cpu"+strconv.Itoa(i), c.User, c.Kernel-c.Idle-c.DPC-c.Interrupt, c.Idle, c.Interrupt, c.DPC))
	}
	return append([]string{line("cpu", all.User, all.Kernel-all.Idle-all.DPC-all.Interrupt, all.Idle, all.Interrupt, all.DPC)}, lines...)
}

// memoryStatusEx is MEMORYSTATUSEX.
type memoryStatusEx struct {
	Length, MemoryLoad                     uint32
	TotalPhys, AvailPhys                   uint64
	TotalPageFile, AvailPageFile           uint64
	TotalVirtual, AvailVirtual, AvailExtra uint64
}

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// pageFileInfo is SYSTEM_PAGEFILE_INFORMATION: a page file, in pages.
type pageFileInfo struct {
	NextEntryOffset, TotalSize, TotalInUse, PeakUsage uint32
	Name                                              windows.NTUnicodeString
}

// memLines is /proc/meminfo's lines, in kB. Available is what Task Manager
// calls available: free and standby. Swap is the page files, as they are
// now (Windows grows them as it needs).
func memLines() []string {
	var lines []string
	m := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r != 0 {
		lines = append(lines, "MemTotal: "+kb(m.TotalPhys), "MemAvailable: "+kb(m.AvailPhys))
	}
	buf := make([]byte, 4096)
	var n uint32
	if windows.NtQuerySystemInformation(windows.SystemPageFileInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n) == nil && n > 0 {
		page := uint64(os.Getpagesize())
		var total, used uint64
		for off := uint32(0); off+uint32(unsafe.Sizeof(pageFileInfo{})) <= n; {
			p := (*pageFileInfo)(unsafe.Pointer(&buf[off]))
			total += uint64(p.TotalSize) * page
			used += uint64(p.TotalInUse) * page
			if p.NextEntryOffset == 0 {
				break
			}
			off += p.NextEntryOffset
		}
		lines = append(lines, "SwapTotal: "+kb(total), "SwapFree: "+kb(total-min(used, total)))
	}
	return lines
}

func kb(b uint64) string { return strconv.FormatUint(b/1024, 10) + " kB" }

// netLines is /proc/net/dev's lines: each network adapter that's hardware
// (no loopback, tunnels, VPNs or the virtual switches WSL and Docker make),
// bytes received and sent so far.
func netLines() []string {
	size := uint32(16 * 1024)
	var buf []byte
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_SKIP_UNICAST|windows.GAA_FLAG_SKIP_ANYCAST|
			windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil
		}
		buf = nil
	}
	if buf == nil {
		return nil
	}
	lines := []string{"Inter-|   Receive", " face |bytes"}
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK || a.IfType == windows.IF_TYPE_TUNNEL {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: a.IfIndex}
		if windows.GetIfEntry2Ex(0, &row) != nil || row.InterfaceAndOperStatusFlags&1 == 0 { // HardwareInterface
			continue
		}
		// Named by index: an adapter's own name can have anything in it.
		lines = append(lines, "eth"+strconv.FormatUint(uint64(a.IfIndex), 10)+": "+strconv.FormatUint(row.InOctets, 10)+
			" 0 0 0 0 0 0 0 "+strconv.FormatUint(row.OutOctets, 10)+" 0 0 0 0 0 0 0")
	}
	return lines
}

// diskPerformance is the start of DISK_PERFORMANCE: bytes so far.
type diskPerformance struct {
	BytesRead, BytesWritten int64
	_                       [80]byte
}

// ioctlDiskPerformance is IOCTL_DISK_PERFORMANCE.
const ioctlDiskPerformance = 0x70020

// diskIOLines is /proc/diskstats' lines: each physical disk's bytes read
// and written so far, in sectors of 512 bytes. Named sda, sdb… as Linux
// would, so they read as whole disks.
func diskIOLines() []string {
	var lines []string
	for i := 0; i < 26; i++ {
		path, _ := windows.UTF16PtrFromString(`\\.\PhysicalDrive` + strconv.Itoa(i))
		h, err := windows.CreateFile(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		var p diskPerformance
		var n uint32
		err = windows.DeviceIoControl(h, ioctlDiskPerformance, nil, 0, (*byte)(unsafe.Pointer(&p)), uint32(unsafe.Sizeof(p)), &n, nil)
		windows.CloseHandle(h)
		if err != nil {
			continue
		}
		lines = append(lines, "8 "+strconv.Itoa(i*16)+" sd"+string(rune('a'+i))+" 0 0 "+strconv.FormatInt(p.BytesRead/512, 10)+
			" 0 0 0 "+strconv.FormatInt(p.BytesWritten/512, 10)+" 0 0 0 0")
	}
	return lines
}

// driveLines is df -kP's lines: each fixed drive with a letter (no
// network, removable or optical drives). The filesystem is the volume's
// name, so a volume with two letters is shown once.
func driveLines() []string {
	out := []string{"Filesystem 1024-blocks Used Available Capacity Mounted on"}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return out
	}
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		letter := string(rune('A'+i)) + ":"
		root, _ := windows.UTF16PtrFromString(letter + `\`)
		if windows.GetDriveType(root) != windows.DRIVE_FIXED {
			continue
		}
		var avail, total, free uint64
		if windows.GetDiskFreeSpaceEx(root, &avail, &total, &free) != nil {
			continue
		}
		vol := make([]uint16, 64)
		dev := letter
		if windows.GetVolumeNameForVolumeMountPoint(root, &vol[0], uint32(len(vol))) == nil {
			dev = windows.UTF16ToString(vol)
		}
		out = append(out, dev+" "+strconv.FormatUint(total/1024, 10)+" "+strconv.FormatUint((total-free)/1024, 10)+" "+
			strconv.FormatUint(avail/1024, 10)+" - "+letter)
	}
	return out
}

// nativeProcs is the probe's procs lines: each process's pid, CPU time so
// far in clock ticks (hundredths of a second, as Linux counts), its memory
// in pages of 4 KiB, its threads and its name. All of them from one call,
// with no process opened: what Task Manager reads. The working set is
// what Linux calls resident.
func nativeProcs() []string {
	size := uint32(512 * 1024)
	var buf []byte
	for range 4 {
		buf = make([]byte, size)
		var n uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &n)
		if err == nil {
			break
		}
		if err != windows.STATUS_INFO_LENGTH_MISMATCH {
			return nil
		}
		buf, size = nil, max(size*2, n+64*1024)
	}
	if buf == nil {
		return nil
	}
	var lines []string
	for off := uint32(0); off+uint32(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})) <= uint32(len(buf)); {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
		if pid := uint64(p.UniqueProcessID); pid != 0 { // not the idle process
			name := strings.TrimSuffix(p.ImageName.String(), ".exe")
			if name == "" {
				name = "System"
			}
			ticks := (p.UserTime + p.KernelTime) / 100000 // 100 ns to 10 ms
			lines = append(lines, strconv.FormatUint(pid, 10)+" "+strconv.FormatInt(ticks, 10)+" "+
				strconv.FormatUint(uint64(p.WorkingSetSize)/4096, 10)+" "+strconv.FormatUint(uint64(p.NumberOfThreads), 10)+" "+name)
		}
		if p.NextEntryOffset == 0 {
			break
		}
		off += p.NextEntryOffset
	}
	return lines
}
