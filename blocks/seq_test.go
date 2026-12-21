package blocks

import (
	"context"
	"fmt"
	"testing"
)

// counter is a module block whose prepare step records Seq and FirstOnPage of its data's key.
func counter(t *testing.T) *Module {
	t.Helper()
	m := New()
	err := m.Define(Def{Type: "counted", Schema: []byte(`{"type":"object","properties":{"key":{"type":"string"}}}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			key, _ := data["key"].(string)
			return map[string]any{"seq": Seq(ctx, key), "first": FirstOnPage(ctx, key)}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// got lists "seq/first" of every view.
func got(vs []View) string {
	var out string
	for _, v := range vs {
		out += fmt.Sprintf("%v/%v ", v.Data["seq"], v.Data["first"])
	}
	return out
}

func TestSeq(t *testing.T) {
	m := counter(t)
	bs := []Block{blk("counted", "", `{"key":"a"}`), blk("counted", "", `{"key":"b"}`), blk("counted", "", `{"key":"a"}`),
		blk("counted", "", `{"key":"a"}`), blk("counted", "", `{"key":"b"}`)}
	// The same key counts 1, 2, 3 within one render; another key counts on its own.
	for range 2 { // and a second Views call (another render) starts again
		vs, err := m.Views(bs, ViewOptions{Ctx: context.Background()})
		if err != nil {
			t.Fatal(err)
		}
		if g := got(vs); g != "1/true 1/true 2/false 3/false 2/false " {
			t.Errorf("views = %q", g)
		}
	}
	// Without a ctx of its own (ViewOptions.Ctx nil) a render counts too.
	vs, err := m.Views(bs[:3], ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if g := got(vs); g != "1/true 1/true 2/false " {
		t.Errorf("views without Ctx = %q", g)
	}
}

func TestFirstOnPage(t *testing.T) {
	// Outside a Views call there is no render: every call is the first, and Seq is 1.
	ctx := context.Background()
	for range 2 {
		if !FirstOnPage(ctx, "a") || Seq(ctx, "a") != 1 {
			t.Error("outside a render: want first and 1")
		}
	}
	// FirstOnPage and Seq keep separate counts: a block may ask both.
	m := New()
	err := m.Define(Def{Type: "both", Schema: []byte(`{"type":"object"}`),
		Prepare: func(ctx context.Context, data map[string]any) (map[string]any, error) {
			return map[string]any{"first": FirstOnPage(ctx, "k"), "seq": Seq(ctx, "k")}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := m.Views([]Block{blk("both", "", `{}`), blk("both", "", `{}`), blk("both", "", `{}`)}, ViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if g := got(vs); g != "1/true 2/false 3/false " {
		t.Errorf("views = %q", g)
	}
}
