//go:build !linux

package service

// HostResource 汇总宿主机/容器可见的 CPU、内存与磁盘占用指标。
type HostResource struct {
	CPUPercent  float64 `json:"cpuPercent"`
	MemUsedMB   int     `json:"memUsedMb"`
	MemTotalMB  int     `json:"memTotalMb"`
	DiskUsedGB  float64 `json:"diskUsedGb"`
	DiskTotalGB float64 `json:"diskTotalGb"`
}

// sampleHostResource 非 Linux 开发环境占位返回零值，避免影响 Windows 本地编译与测试。
func sampleHostResource(_ string) HostResource {
	return HostResource{}
}
