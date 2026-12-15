//go:build linux

package service

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// HostResource 汇总宿主机/容器可见的 CPU、内存与磁盘占用指标。
type HostResource struct {
	CPUPercent  float64 `json:"cpuPercent"`
	MemUsedMB   int     `json:"memUsedMb"`
	MemTotalMB  int     `json:"memTotalMb"`
	DiskUsedGB  float64 `json:"diskUsedGb"`
	DiskTotalGB float64 `json:"diskTotalGb"`
}

var (
	cpuMu        sync.Mutex
	prevCPUIdle  uint64
	prevCPUTotal uint64
)

// sampleHostResource 在 Linux 容器环境下通过 /proc 与 statfs 读取真实 CPU、内存与磁盘数据。
func sampleHostResource(diskPath string) HostResource {
	var res HostResource
	res.CPUPercent = readLinuxCPUPercent()
	res.MemUsedMB, res.MemTotalMB = readLinuxMemMB()
	res.DiskUsedGB, res.DiskTotalGB = readDiskGB(diskPath)
	return res
}

func readLinuxCPUPercent() float64 {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if !scanner.Scan() {
		return 0
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0
	}
	var total, idle uint64
	for i := 1; i < len(fields); i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			continue
		}
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}

	cpuMu.Lock()
	defer cpuMu.Unlock()
	if prevCPUTotal == 0 || total <= prevCPUTotal {
		prevCPUIdle = idle
		prevCPUTotal = total
		return 0
	}
	deltaTotal := float64(total - prevCPUTotal)
	deltaIdle := float64(idle - prevCPUIdle)
	prevCPUIdle = idle
	prevCPUTotal = total
	pct := (1.0 - deltaIdle/deltaTotal) * 100.0
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

func readLinuxMemMB() (usedMB, totalMB int) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	var totalKB, availKB int64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			totalKB = parseMeminfoKB(line)
		} else if strings.HasPrefix(line, "MemAvailable:") {
			availKB = parseMeminfoKB(line)
		}
	}
	if totalKB <= 0 {
		return 0, 0
	}
	usedKB := totalKB - availKB
	if usedKB < 0 {
		usedKB = 0
	}
	return int(usedKB / 1024), int(totalKB / 1024)
}

func parseMeminfoKB(line string) int64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	v, _ := strconv.ParseInt(fields[1], 10, 64)
	return v
}

func readDiskGB(path string) (usedGB, totalGB float64) {
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	total := float64(st.Blocks) * float64(st.Bsize)
	avail := float64(st.Bavail) * float64(st.Bsize)
	used := total - avail
	if used < 0 {
		used = 0
	}
	const gb = 1024 * 1024 * 1024
	return used / gb, total / gb
}
