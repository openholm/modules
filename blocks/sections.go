package blocks

// SectionGroup is a run of blocks under one section block, for a theme that lays the page out in bands.
type SectionGroup struct {
	Head   *View  // the section block; nil for a hero group or blocks before the first section
	Blocks []View // in order, the head excluded
}

// GroupSections splits vs into section groups, the template func "sectionGroups":
//   - a section block starts a group that lasts until the next section;
//   - blocks before the first section form a group without a head;
//   - a hero always ends the group before it and is a group of its own, without a head;
//   - a group is kept when it has a head or blocks (a section with nothing after it is kept);
//   - an empty section (View.EmptySection) starts no group: the blocks around it stay in one group.
//
// No other block is dropped or reordered.
func GroupSections(vs []View) []SectionGroup {
	out := []SectionGroup{}
	var cur SectionGroup
	flush := func() {
		if cur.Head != nil || len(cur.Blocks) > 0 {
			out = append(out, cur)
		}
		cur = SectionGroup{}
	}
	for i := range vs {
		switch vs[i].Type {
		case "section":
			if vs[i].EmptySection() {
				continue
			}
			flush()
			head := vs[i]
			cur.Head = &head
		case "hero":
			flush()
			out = append(out, SectionGroup{Blocks: []View{vs[i]}})
		default:
			cur.Blocks = append(cur.Blocks, vs[i])
		}
	}
	flush()
	return out
}
