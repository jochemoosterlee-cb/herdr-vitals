package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// On Linux, this machine is read straight from /proc by the sampler, with
// no shell: the probe starts a dozen programs a round (cat, df, uname…),
// and always running, that's most of what it costs. What's read is the
// same as the lite probe's, in the same shape, so parseSample takes it
// as it is.

// nativeLite is whether this machine can be read without the probe.
func nativeLite() bool { return true }

// nativeSections is a round of the lite probe, read here.
func nativeSections() map[string][]string {
	lines := func(path string) []string {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	}
	host, _ := os.Hostname()
	kernel := strings.TrimSpace(strings.Join(lines("/proc/sys/kernel/osrelease"), ""))
	sec := map[string][]string{
		"os":        {"linux"},
		"host":      {host, kernel, unameArch()},
		"stat":      lines("/proc/stat"),
		"loadavg":   lines("/proc/loadavg"),
		"meminfo":   lines("/proc/meminfo"),
		"uptime":    lines("/proc/uptime"),
		"netdev":    lines("/proc/net/dev"),
		"diskstats": lines("/proc/diskstats"),
		"df":        statfsLines(),
	}
	for _, l := range lines("/etc/os-release") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			sec["release"] = []string{strings.Trim(v, `"`)}
		}
	}
	return sec
}

// remoteFS are filesystems on other machines: asking one that's gone how
// full it is can hang, and it isn't this machine's to fill.
var remoteFS = map[string]bool{"nfs": true, "nfs4": true, "cifs": true, "smbfs": true, "sshfs": true,
	"fuse.sshfs": true, "9p": true, "afs": true, "ceph": true, "glusterfs": true, "fuse.rclone": true}

// statfsLines is df -kP's lines, from the mounts and statfs: what parseDF
// reads.
func statfsLines() []string {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil
	}
	defer f.Close()
	out := []string{"Filesystem 1024-blocks Used Available Capacity Mounted on"}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) < 3 || remoteFS[fl[2]] {
			continue
		}
		dev, mount := fl[0], unescapeMount(fl[1])
		if !strings.HasPrefix(dev, "/") || !realFilesystem(dev, mount) {
			continue // not a device: proc, tmpfs, cgroups…
		}
		var st syscall.Statfs_t
		if syscall.Statfs(mount, &st) != nil {
			continue
		}
		bs := uint64(st.Bsize)
		size, avail := st.Blocks*bs/1024, st.Bavail*bs/1024
		used := (st.Blocks - st.Bfree) * bs / 1024
		out = append(out, dev+" "+strconv.FormatUint(size, 10)+" "+strconv.FormatUint(used, 10)+" "+
			strconv.FormatUint(avail, 10)+" - "+mount)
	}
	return out
}

// unescapeMount undoes /proc/mounts' octal escapes: a space is \040.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// nativeProcs is the probe's procs lines, from /proc/<pid>/stat: each
// process's pid, CPU time so far (user and system, in clock ticks), its
// resident pages, its threads and its name.
func nativeProcs() []string {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		pid := e.Name()
		if pid[0] < '0' || pid[0] > '9' {
			continue
		}
		data, err := os.ReadFile("/proc/" + pid + "/stat")
		if err != nil {
			continue // gone
		}
		s := string(data)
		o, c := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if o < 0 || c < o {
			continue
		}
		f := strings.Fields(s[c+1:])
		if len(f) < 22 {
			continue
		}
		ticks := atou(f[11]) + atou(f[12])
		out = append(out, pid+" "+strconv.FormatUint(ticks, 10)+" "+f[21]+" "+f[17]+" "+s[o+1:c])
	}
	return out
}
