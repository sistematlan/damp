package internal

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"testing"
)

func TestEffectiveMemoryUsage(t *testing.T) {
	tests := []struct {
		name                         string
		usage, inactive, cache, want uint64
	}{
		{"subtracts cgroup v2 inactive pages", 500, 100, 200, 400},
		{"falls back to cgroup v1 cache", 500, 0, 200, 300},
		{"never underflows", 100, 200, 0, 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := effectiveMemoryUsage(test.usage, test.inactive, test.cache); got != test.want {
				t.Fatalf("effectiveMemoryUsage() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestMemoryPressure(t *testing.T) {
	tests := []struct {
		percent float64
		limited bool
		want    string
	}{
		{99, false, "unbounded"},
		{74.9, true, "ok"},
		{75, true, "warning"},
		{89.9, true, "warning"},
		{90, true, "critical"},
	}
	for _, test := range tests {
		if got := memoryPressure(test.percent, test.limited); got != test.want {
			t.Errorf("memoryPressure(%v, %v) = %q, want %q", test.percent, test.limited, got, test.want)
		}
	}
}

func TestBelongsToProject(t *testing.T) {
	tests := []struct {
		container, project string
		want               bool
	}{
		{"mancii", "mancii", true},
		{"mancii-web", "mancii", true},
		{"mancii-app", "mancii", true},
		{"mancii-nginx", "mancii", true},
		{"mancii2", "mancii", false},
		{"other-mancii", "mancii", false},
	}
	for _, test := range tests {
		if got := belongsToProject(test.container, test.project); got != test.want {
			t.Errorf("belongsToProject(%q, %q) = %v, want %v", test.container, test.project, got, test.want)
		}
	}
}

func TestIsContainerDampManagedIncludesStoppedOnNetwork(t *testing.T) {
	// Stopped container still retains NetworkSettings.Networks["damp"]
	nets := map[string]json.RawMessage{"damp": json.RawMessage(`{}`)}
	if !isContainerDampManaged("my-stopped-app", nil, nets) {
		t.Fatal("expected stopped container attached to damp network to be managed")
	}

	// Container with explicit label
	labels := map[string]string{"com.damp.managed": "true"}
	if !isContainerDampManaged("custom-container", labels, nil) {
		t.Fatal("expected labeled container to be managed")
	}

	// Unrelated container on default bridge
	foreignNets := map[string]json.RawMessage{"bridge": json.RawMessage(`{}`)}
	if isContainerDampManaged("random-postgres", nil, foreignNets) {
		t.Fatal("expected unrelated container on default bridge to not be managed")
	}
}

func buildDockerLogFrame(stream byte, msg string) []byte {
	buf := make([]byte, 8+len(msg))
	buf[0] = stream
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(msg)))
	copy(buf[8:], msg)
	return buf
}

func TestDemuxDockerLogsPreservesMultilineAndShortLines(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(buildDockerLogFrame(1, "ok\n"))
	stream.Write(buildDockerLogFrame(2, "Fatal error:\n  at index.php:42\n  at Router.php:10\n"))

	var got []string
	err := demuxDockerLogs(&stream, func(line string) error {
		got = append(got, line)
		return nil
	})
	if err != nil {
		t.Fatalf("demuxDockerLogs failed: %v", err)
	}

	want := []string{
		"ok",
		"Fatal error:",
		"  at index.php:42",
		"  at Router.php:10",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("demuxDockerLogs() = %#v, want %#v", got, want)
	}
}
