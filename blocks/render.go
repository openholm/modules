package blocks

import (
	"fmt"
	"html/template"
	"strings"

	"openholm.com/core/theme"
)

// renderFuncs builds the theme-bound template funcs renderBlock, renderBlocks and inline for one theme.
// It only captures h: the core calls it once with a stub Handle to learn the names.
func renderFuncs(h theme.Handle) template.FuncMap {
	renderBlock := func(v View) (template.HTML, error) {
		name, ok := h.First("block/" + v.Type)
		if !ok {
			h.Warn("block/"+v.Type, "theme has no template for block")
			return "", nil
		}
		out, err := h.Execute(name, v)
		if err != nil {
			return "", fmt.Errorf("renderBlock %q: %w", v.Type, err)
		}
		if v.Preview {
			out = `<div data-openholm-block="` + template.HTML(template.HTMLEscapeString(v.ID)) + `" style="display:contents">` + out + `</div>`
		}
		return out, nil
	}
	renderBlocks := func(vs []View) (template.HTML, error) {
		parts := make([]string, 0, len(vs))
		for _, v := range vs {
			out, err := renderBlock(v)
			if err != nil {
				return "", err
			}
			parts = append(parts, string(out))
		}
		return template.HTML(strings.Join(parts, "\n")), nil
	}
	return template.FuncMap{"renderBlock": renderBlock, "renderBlocks": renderBlocks, "inline": inlineFunc(h)}
}
