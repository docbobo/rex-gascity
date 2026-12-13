package rex

import (
	"reflect"
	"testing"
)

// TestBuildWindow pins the one rule both view readers share: layers flatten in
// order, a repeated block id is one block, and the first non-empty label and
// owner win without a later empty value clearing them. Rect inputs are
// optional, so a source with no layout leaves the output rect zero.
func TestBuildWindow(t *testing.T) {
	rectA := [4]float64{0.1, 0.2, 0.3, 0.4}
	rectB := [4]float64{0, 0, 0.5, 1}
	zero := [4]float64{}

	tests := []struct {
		name string
		in   WindowInput
		want Window
	}{
		{
			name: "metadata and first-seen order across layers",
			in: WindowInput{
				ID:             "window:1",
				Label:          "tab",
				FocusedBlockID: "block:2",
				Layers: []LayerInput{
					{Blocks: []BlockInput{
						{ID: "block:1", Label: "one", Owner: "client:a"},
						{ID: "block:2", Label: "two"},
					}},
					{Blocks: []BlockInput{{ID: "block:3", Label: "three"}}},
				},
			},
			want: Window{
				ID:             "window:1",
				Label:          "tab",
				FocusedBlockID: "block:2",
				Blocks: []Block{
					{ID: "block:1", Label: "one", Owner: "client:a"},
					{ID: "block:2", Label: "two"},
					{ID: "block:3", Label: "three"},
				},
			},
		},
		{
			// A layout-only input is appended to its own layer by the live
			// adapter, so it must precede blocks from a later layer.
			name: "blocks added to an earlier layer keep their layer position",
			in: WindowInput{
				ID: "window:1",
				Layers: []LayerInput{
					{Blocks: []BlockInput{{ID: "block:1"}, {ID: "block:9"}}},
					{Blocks: []BlockInput{{ID: "block:2"}}},
				},
			},
			want: Window{
				ID: "window:1",
				Blocks: []Block{
					{ID: "block:1"},
					{ID: "block:9"},
					{ID: "block:2"},
				},
			},
		},
		{
			name: "repeated id is one block and first non-empty label and owner win",
			in: WindowInput{
				ID: "window:1",
				Layers: []LayerInput{
					{Blocks: []BlockInput{{ID: "block:1"}, {ID: "block:2", Label: "x"}}},
					{Blocks: []BlockInput{
						{ID: "block:1", Label: "agent", Owner: "client:7"},
						{ID: "block:2", Label: "later"},
					}},
				},
			},
			want: Window{
				ID: "window:1",
				Blocks: []Block{
					{ID: "block:1", Label: "agent", Owner: "client:7"},
					{ID: "block:2", Label: "x"},
				},
			},
		},
		{
			name: "later empty label and owner do not clear an earlier value",
			in: WindowInput{
				ID: "window:1",
				Layers: []LayerInput{
					{Blocks: []BlockInput{{ID: "block:1", Label: "agent", Owner: "client:7"}}},
					{Blocks: []BlockInput{{ID: "block:1", Label: "", Owner: ""}}},
				},
			},
			want: Window{
				ID:     "window:1",
				Blocks: []Block{{ID: "block:1", Label: "agent", Owner: "client:7"}},
			},
		},
		{
			name: "nil rect stays zero",
			in: WindowInput{
				ID:     "window:1",
				Layers: []LayerInput{{Blocks: []BlockInput{{ID: "block:1"}}}},
			},
			want: Window{
				ID:     "window:1",
				Blocks: []Block{{ID: "block:1"}},
			},
		},
		{
			name: "first-seen rect is used",
			in: WindowInput{
				ID:     "window:1",
				Layers: []LayerInput{{Blocks: []BlockInput{{ID: "block:1", Rect: &rectB}}}},
			},
			want: Window{
				ID:     "window:1",
				Blocks: []Block{{ID: "block:1", Rect: rectB}},
			},
		},
		{
			name: "later non-nil rect fills an earlier zero rect",
			in: WindowInput{
				ID: "window:1",
				Layers: []LayerInput{
					{Blocks: []BlockInput{{ID: "block:1"}}},
					{Blocks: []BlockInput{{ID: "block:1", Rect: &rectA}}},
				},
			},
			want: Window{
				ID:     "window:1",
				Blocks: []Block{{ID: "block:1", Rect: rectA}},
			},
		},
		{
			name: "nil and zero rects do not clear a known rect",
			in: WindowInput{
				ID: "window:1",
				Layers: []LayerInput{
					{Blocks: []BlockInput{{ID: "block:1", Rect: &rectA}}},
					{Blocks: []BlockInput{{ID: "block:1"}}},
					{Blocks: []BlockInput{{ID: "block:1", Rect: &zero}}},
				},
			},
			want: Window{
				ID:     "window:1",
				Blocks: []Block{{ID: "block:1", Rect: rectA}},
			},
		},
		{
			name: "no blocks yields a nil Blocks slice",
			in:   WindowInput{ID: "window:1", Layers: []LayerInput{{}, {}}},
			want: Window{ID: "window:1", Blocks: nil},
		},
		{
			name: "no layers yields a nil Blocks slice",
			in:   WindowInput{ID: "window:1"},
			want: Window{ID: "window:1", Blocks: nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildWindow(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("BuildWindow(%+v) = %+v, want %+v", tt.in, got, tt.want)
			}
		})
	}
}
