package rex

// BlockInput is one block as a view source lists it. Rect is nil when the
// source cannot name a rect: the listener document carries no layout, so its
// adapter passes nil and the output block keeps the zero rect that rex.Block
// documents as "layout unknown".
type BlockInput struct {
	ID    BlockID
	Label string
	Owner string
	Rect  *[4]float64
}

// LayerInput is one layer's blocks in listed order. A source that knows blocks
// the layer does not list (the live layout tree) appends them here in the order
// the output should show them, so a layer's own blocks stay ahead of a later
// layer's.
type LayerInput struct {
	Blocks []BlockInput
}

// WindowInput is one window's metadata and layers.
type WindowInput struct {
	ID             WindowID
	Label          string
	FocusedBlockID BlockID
	Layers         []LayerInput
}

// BuildWindow flattens layers into one block list: one Block per distinct id in
// first-seen order, the first non-empty label and owner, and the first non-zero
// rect. A nil or zero rect never clears a known one. A window with no blocks
// yields a nil Blocks slice, the shape both view readers produced before this
// builder existed.
//
// It performs no I/O, holds no state and cannot fail.
func BuildWindow(in WindowInput) Window {
	win := Window{
		ID:             in.ID,
		Label:          in.Label,
		FocusedBlockID: in.FocusedBlockID,
	}
	listed := 0
	for _, layer := range in.Layers {
		listed += len(layer.Blocks)
	}
	index := make(map[BlockID]int, listed)
	if listed > 0 {
		win.Blocks = make([]Block, 0, listed)
	}
	for _, layer := range in.Layers {
		for _, b := range layer.Blocks {
			if i, ok := index[b.ID]; ok {
				if b.Label != "" && win.Blocks[i].Label == "" {
					win.Blocks[i].Label = b.Label
				}
				if b.Owner != "" && win.Blocks[i].Owner == "" {
					win.Blocks[i].Owner = b.Owner
				}
				if win.Blocks[i].Rect == ([4]float64{}) && b.Rect != nil {
					win.Blocks[i].Rect = *b.Rect
				}
				continue
			}
			index[b.ID] = len(win.Blocks)
			var rect [4]float64
			if b.Rect != nil {
				rect = *b.Rect
			}
			win.Blocks = append(win.Blocks, Block{ID: b.ID, Label: b.Label, Owner: b.Owner, Rect: rect})
		}
	}
	return win
}
