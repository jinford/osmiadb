package memlimit

import (
	"testing"
	"testing/fstest"
)

const gib = 1 << 30

// meminfo is a /proc/meminfo of a host with 16 GiB.
const meminfo = "MemTotal:       16777216 kB\nMemFree:         1000000 kB\n"

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func TestUsable(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
		want  int64
	}{
		{
			name:  "no cgroup",
			files: fstest.MapFS{"proc/meminfo": file(meminfo)},
			want:  16 * gib,
		},
		{
			name: "a cgroup of version 2 with a limit",
			files: fstest.MapFS{
				"proc/meminfo":                   file(meminfo),
				"proc/self/cgroup":               file("0::/app\n"),
				"sys/fs/cgroup/app/memory.max":   file("2147483648\n"),
				"sys/fs/cgroup/other/memory.max": file("1073741824\n"),
			},
			want: 2 * gib,
		},
		{
			name: "a cgroup of version 2 without a limit",
			files: fstest.MapFS{
				"proc/meminfo":                 file(meminfo),
				"proc/self/cgroup":             file("0::/app\n"),
				"sys/fs/cgroup/app/memory.max": file("max\n"),
			},
			want: 16 * gib,
		},
		{
			name: "a parent cgroup with a smaller limit",
			files: fstest.MapFS{
				"proc/meminfo":                     file(meminfo),
				"proc/self/cgroup":                 file("0::/pod/app\n"),
				"sys/fs/cgroup/pod/memory.max":     file("1073741824\n"),
				"sys/fs/cgroup/pod/app/memory.max": file("max\n"),
			},
			want: 1 * gib,
		},
		{
			name: "a container that sees its cgroup at the root",
			files: fstest.MapFS{
				"proc/meminfo":             file(meminfo),
				"proc/self/cgroup":         file("0::/kubepods/pod1/abc\n"),
				"sys/fs/cgroup/memory.max": file("3221225472\n"),
			},
			want: 3 * gib,
		},
		{
			name: "a cgroup of version 1",
			files: fstest.MapFS{
				"proc/meminfo":     file(meminfo),
				"proc/self/cgroup": file("12:cpu,cpuacct:/docker/abc\n4:memory:/docker/abc\n"),
				"sys/fs/cgroup/memory/memory.limit_in_bytes": file("4294967296\n"),
			},
			want: 4 * gib,
		},
		{
			name: "a cgroup of version 1 without a limit",
			files: fstest.MapFS{
				"proc/meminfo":     file(meminfo),
				"proc/self/cgroup": file("4:memory:/\n"),
				"sys/fs/cgroup/memory/memory.limit_in_bytes": file("9223372036854771712\n"),
			},
			want: 16 * gib,
		},
		{
			name: "a limit larger than the host",
			files: fstest.MapFS{
				"proc/meminfo":                 file(meminfo),
				"proc/self/cgroup":             file("0::/app\n"),
				"sys/fs/cgroup/app/memory.max": file("68719476736\n"),
			},
			want: 16 * gib,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Usable(tt.files)
			if err != nil || got != tt.want {
				t.Errorf("Usable() = %d, %v; want %d, nil", got, err, tt.want)
			}
		})
	}
}

func TestUsableFailsOnAFileThatItCannotRead(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
	}{
		{name: "no /proc/meminfo", files: fstest.MapFS{}},
		{name: "no MemTotal", files: fstest.MapFS{"proc/meminfo": file("MemFree: 1 kB\n")}},
		{name: "a MemTotal that is not a size", files: fstest.MapFS{"proc/meminfo": file("MemTotal: many kB\n")}},
		{
			name: "a limit that is not a size",
			files: fstest.MapFS{
				"proc/meminfo":                 file(meminfo),
				"proc/self/cgroup":             file("0::/app\n"),
				"sys/fs/cgroup/app/memory.max": file("lots\n"),
			},
		},
		{
			name: "a limit that is a directory",
			files: fstest.MapFS{
				"proc/meminfo":                           file(meminfo),
				"proc/self/cgroup":                       file("0::/app\n"),
				"sys/fs/cgroup/app/memory.max/something": file(""),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := Usable(tt.files); err == nil {
				t.Errorf("Usable() = %d, nil; want an error", got)
			}
		})
	}
}
