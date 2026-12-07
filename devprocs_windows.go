package main

import (
	"encoding/binary"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The dev processes, read on Windows from the system's own calls, with no
// WMI: every process from one NtQuerySystemInformation, the ports listened on
// from the TCP tables, and a process's command line (and, for a few, its
// working folder) only when it's needed, from the process itself.

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// systemProcesses is SystemProcessInformation: every process, one after another.
func systemProcesses() []byte {
	size := uint32(512 * 1024)
	for range 4 {
		buf := make([]byte, size)
		var n uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &n)
		if err == nil {
			return buf
		}
		if err != windows.STATUS_INFO_LENGTH_MISMATCH {
			return nil
		}
		size = max(size*2, n+64*1024)
	}
	return nil
}

// listeningPorts is each process's TCP ports listened on, IPv4 and IPv6.
func listeningPorts() map[int][]int {
	ports := map[int][]int{}
	seen := map[[2]int]bool{}
	add := func(pid, port int) {
		if !seen[[2]int{pid, port}] {
			seen[[2]int{pid, port}] = true
			ports[pid] = append(ports[pid], port)
		}
	}
	for _, af := range []uint32{windows.AF_INET, windows.AF_INET6} {
		var size uint32
		procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), 3, 0) // TCP_TABLE_OWNER_PID_LISTENER
		if size == 0 {
			continue
		}
		var buf []byte
		ok := false
		for range 3 {
			size += 4096
			buf = make([]byte, size)
			r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(af), 3, 0)
			if r == 0 {
				ok = true
				break
			}
			if r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
				break
			}
		}
		if !ok {
			continue
		}
		n := int(binary.LittleEndian.Uint32(buf))
		row, portAt, pidAt := 24, 8, 20 // MIB_TCPROW_OWNER_PID
		if af == windows.AF_INET6 {
			row, portAt, pidAt = 56, 20, 52 // MIB_TCP6ROW_OWNER_PID
		}
		for i := 0; i < n; i++ {
			off := 4 + i*row
			if off+row > len(buf) {
				break
			}
			p := binary.LittleEndian.Uint32(buf[off+portAt:])
			port := int((p&0xff)<<8 | (p>>8)&0xff)
			add(int(binary.LittleEndian.Uint32(buf[off+pidAt:])), port)
		}
	}
	return ports
}

// devRead is every process now, with its ports.
func devRead() ([]*devProc, devSource, error) {
	buf := systemProcesses()
	if buf == nil {
		return nil, nil, windows.ERROR_NOT_ENOUGH_MEMORY
	}
	ports := listeningPorts()
	var procs []*devProc
	for off := uint32(0); off+uint32(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})) <= uint32(len(buf)); {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
		if pid := int(p.UniqueProcessID); pid != 0 {
			name := p.ImageName.String()
			if name == "" {
				name = "System"
			}
			procs = append(procs, &devProc{PID: pid, PPID: int(p.InheritedFromUniqueProcessID), Name: name, Created: p.CreateTime,
				Mem: uint64(p.WorkingSetSize), Ports: ports[pid]})
		}
		if p.NextEntryOffset == 0 {
			break
		}
		off += p.NextEntryOffset
	}
	return procs, winDevSource{}, nil
}

type winDevSource struct{}

// open opens p, if it's still the process that was read (not another with its pid).
func openDev(p *devProc, access uint32) (windows.Handle, bool) {
	h, err := windows.OpenProcess(access, false, uint32(p.PID))
	if err != nil {
		return 0, false
	}
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil && p.Created != 0 && c.Nanoseconds() != filetimeToTime(p.Created).UnixNano() {
		windows.CloseHandle(h)
		return 0, false
	}
	return h, true
}

func (winDevSource) cmd(p *devProc) string {
	h, ok := openDev(p, windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if !ok {
		return ""
	}
	defer windows.CloseHandle(h)
	size := uint32(8192)
	for range 3 {
		buf := make([]byte, size)
		var n uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &n)
		if err == nil {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
		}
		if n <= size {
			return ""
		}
		size = n + 64
	}
	return ""
}

func (winDevSource) path(p *devProc) string {
	h, ok := openDev(p, windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if !ok {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func readMem(h windows.Handle, addr uint64, n int) []byte {
	if addr == 0 || n <= 0 {
		return nil
	}
	b := make([]byte, n)
	var got uintptr
	if windows.ReadProcessMemory(h, uintptr(addr), &b[0], uintptr(n), &got) != nil {
		return nil
	}
	return b
}

func utf16Bytes(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

// peb is a process's working folder and a few npm variables, read from its
// PEB: 64-bit processes this user may read, others come back empty.
func (winDevSource) peb(p *devProc) devPEB {
	var r devPEB
	h, ok := openDev(p, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ)
	if !ok {
		return r
	}
	defer windows.CloseHandle(h)
	var wow bool
	if windows.IsWow64Process(h, &wow) == nil && wow {
		return r
	}
	var pbi windows.PROCESS_BASIC_INFORMATION
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&pbi), uint32(unsafe.Sizeof(pbi)), &n) != nil {
		return r
	}
	peb := readMem(h, uint64(uintptr(unsafe.Pointer(pbi.PebBaseAddress)))+0x20, 8)
	if peb == nil {
		return r
	}
	pp := binary.LittleEndian.Uint64(peb)
	par := readMem(h, pp, 0x3F8)
	if par == nil {
		par = readMem(h, pp, 0x88)
	}
	if par == nil {
		return r
	}
	cwdLen := int(binary.LittleEndian.Uint16(par[0x38:]))
	if cwd := readMem(h, binary.LittleEndian.Uint64(par[0x40:]), cwdLen); cwd != nil {
		r.Cwd = strings.TrimRight(utf16Bytes(cwd), `\`)
	}
	envPtr := binary.LittleEndian.Uint64(par[0x80:])
	var envSize uint64
	if len(par) >= 0x3F8 {
		envSize = binary.LittleEndian.Uint64(par[0x3F0:])
	}
	first := uint64(65536)
	if envSize > 0 {
		first = envSize
	}
	var env []byte
	for _, size := range []int{int(min(first, 262144)), 32768, 8192} {
		if env = readMem(h, envPtr, size); env != nil {
			break
		}
	}
	if env == nil {
		return r
	}
	for _, kv := range strings.Split(utf16Bytes(env), "\x00") {
		if len(kv) < 2 {
			continue
		}
		eq := strings.Index(kv[1:], "=")
		if eq < 0 {
			continue
		}
		k, v := kv[:eq+1], kv[eq+2:]
		switch {
		case strings.EqualFold(k, "INIT_CWD"):
			r.InitCwd = v
		case strings.EqualFold(k, "npm_package_name"):
			r.Pkg = v
		case strings.EqualFold(k, "PWD"):
			r.Pwd = v
		}
	}
	return r
}

// devKill stops a process and everything it started.
func devKill(pid int) (bool, string) {
	cmd := exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T", "/F")
	hideConsole(cmd)
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return err == nil, msg
}
