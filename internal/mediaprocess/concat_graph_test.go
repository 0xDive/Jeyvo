package mediaprocess

import (
	"strings"
	"testing"
)

func TestSkipUnnecessaryScalingAndKeepNormalization(t *testing.T) {
	graph := concatFilterGraph([][2]int{{1920, 1080}, {1920, 1080}, {1280, 720}}, 1920, 1080, true)
	for _, input := range []string{"[3:a:0]", "[4:a:0]", "[5:a:0]"} {
		if !strings.Contains(graph, input) {
			t.Fatalf("missing independent input %s: %s", input, graph)
		}
	}
	if strings.Count(graph, "scale=") != 1 || !strings.Contains(graph, "[2:v:0]settb=AVTB,setpts=PTS-STARTPTS,scale=1920:1080:flags=bicubic") {
		t.Fatalf("expected scaler on only the mismatched part: %s", graph)
	}
	if strings.Count(graph, "format=yuv420p") != 3 || !strings.Contains(graph, "concat=n=3:v=1:a=1") {
		t.Fatalf("lost filter-graph normalization: %s", graph)
	}
	graph = concatFilterGraph([][2]int{{320, 180}, {320, 180}}, 320, 180, false)
	if strings.Contains(graph, "scale=") || !strings.Contains(graph, "concat=n=2:v=1:a=0") {
		t.Fatalf("unexpected scaling or audio in video-only graph: %s", graph)
	}
}
