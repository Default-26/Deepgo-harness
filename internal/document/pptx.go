package document

import (
	"errors"
	"fmt"
	"strings"
)

const maxSlides = 100

const slideNS = `xmlns:a="` + nsDraw + `" xmlns:r="` + nsRel + `" xmlns:p="` + nsSlide + `"`

const groupShape = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`

// textBox is a positioned box of paragraphs; size is in hundredths of a point.
func textBox(id, y, height, size int, bullets bool, lines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Text %d"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="838200" y="%d"/><a:ext cx="10515600" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square"><a:normAutofit/></a:bodyPr><a:lstStyle/>`, id, id, y, height)
	if len(lines) == 0 {
		lines = []string{""}
	}
	for _, line := range lines {
		b.WriteString("<a:p>")
		side := ""
		if rightToLeft(line) {
			side = ` rtl="1" algn="r"`
		}
		if bullets && line != "" {
			fmt.Fprintf(&b, `<a:pPr marL="342900" indent="-342900"%s><a:buChar char="•"/></a:pPr>`, side)
		} else {
			fmt.Fprintf(&b, `<a:pPr%s><a:buNone/></a:pPr>`, side)
		}
		if line != "" {
			bold := ""
			if !bullets {
				bold = ` b="1"`
			}
			fmt.Fprintf(&b, `<a:r><a:rPr lang="en-US" sz="%d"%s dirty="0"/><a:t>%s</a:t></a:r>`, size, bold, escape(line))
		}
		b.WriteString("</a:p>")
	}
	b.WriteString("</p:txBody></p:sp>")
	return b.String()
}

// theme is the smallest one PowerPoint accepts: every list needs three entries.
func theme() string {
	color := func(name, rgb string) string {
		return `<a:` + name + `><a:srgbClr val="` + rgb + `"/></a:` + name + `>`
	}
	var colors strings.Builder
	for _, c := range [][2]string{{"dk1", "000000"}, {"lt1", "FFFFFF"}, {"dk2", "1F2937"}, {"lt2", "F3F4F6"},
		{"accent1", "2563EB"}, {"accent2", "DC2626"}, {"accent3", "16A34A"}, {"accent4", "9333EA"},
		{"accent5", "0891B2"}, {"accent6", "EA580C"}, {"hlink", "2563EB"}, {"folHlink", "7C3AED"}} {
		colors.WriteString(color(c[0], c[1]))
	}
	font := `<a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/>`
	fill := strings.Repeat(`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`, 3)
	line := strings.Repeat(`<a:ln><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln>`, 3)
	effect := strings.Repeat(`<a:effectStyle><a:effectLst/></a:effectStyle>`, 3)
	return `<a:theme xmlns:a="` + nsDraw + `" name="DeepGo"><a:themeElements><a:clrScheme name="DeepGo">` + colors.String() +
		`</a:clrScheme><a:fontScheme name="DeepGo"><a:majorFont>` + font + `</a:majorFont><a:minorFont>` + font + `</a:minorFont></a:fontScheme>` +
		`<a:fmtScheme name="DeepGo"><a:fillStyleLst>` + fill + `</a:fillStyleLst><a:lnStyleLst>` + line + `</a:lnStyleLst><a:effectStyleLst>` +
		effect + `</a:effectStyleLst><a:bgFillStyleLst>` + fill + `</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`
}

func pptxParts(lines []string) ([]part, error) {
	type slide struct {
		title   string
		bullets []string
	}
	var slides []slide
	for _, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line == "---":
		case strings.HasPrefix(line, "#"):
			slides = append(slides, slide{title: strings.TrimSpace(strings.TrimLeft(line, "#"))})
		default:
			if len(slides) == 0 {
				return nil, errors.New(`start each slide with a "# Title" line`)
			}
			line = strings.TrimPrefix(strings.TrimPrefix(line, "- "), "* ")
			s := &slides[len(slides)-1]
			s.bullets = append(s.bullets, strings.ReplaceAll(line, "**", ""))
		}
	}
	if len(slides) == 0 || len(slides) > maxSlides {
		return nil, fmt.Errorf("a presentation needs 1 to %d slides", maxSlides)
	}
	types := [][2]string{
		{"ppt/presentation.xml", "presentationml.presentation.main"},
		{"ppt/slideMasters/slideMaster1.xml", "presentationml.slideMaster"},
		{"ppt/slideLayouts/slideLayout1.xml", "presentationml.slideLayout"},
		{"ppt/theme/theme1.xml", "theme"},
	}
	links := [][2]string{{"slideMaster", "slideMasters/slideMaster1.xml"}, {"theme", "theme/theme1.xml"}}
	var ids strings.Builder
	var parts []part
	for i, s := range slides {
		file := fmt.Sprintf("slides/slide%d.xml", i+1)
		parts = append(parts,
			part{"ppt/" + file, `<p:sld ` + slideNS + `><p:cSld><p:spTree>` + groupShape +
				textBox(2, 365125, 1325563, 4000, false, []string{s.title}) +
				textBox(3, 1825625, 4351338, 2400, true, s.bullets) + `</p:spTree></p:cSld></p:sld>`},
			part{fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", i+1), rels([2]string{"slideLayout", "../slideLayouts/slideLayout1.xml"})})
		types = append(types, [2]string{"ppt/" + file, "presentationml.slide"})
		links = append(links, [2]string{"slide", file})
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, len(links))
	}
	return append(parts,
		part{"[Content_Types].xml", contentTypes(types...)},
		part{"_rels/.rels", rels([2]string{"officeDocument", "ppt/presentation.xml"})},
		part{"ppt/_rels/presentation.xml.rels", rels(links...)},
		part{"ppt/presentation.xml", `<p:presentation ` + slideNS + `><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>` +
			`<p:sldIdLst>` + ids.String() + `</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`},
		part{"ppt/slideMasters/slideMaster1.xml", `<p:sldMaster ` + slideNS + `><p:cSld><p:spTree>` + groupShape + `</p:spTree></p:cSld>` +
			`<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>` +
			`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`},
		part{"ppt/slideMasters/_rels/slideMaster1.xml.rels", rels([2]string{"slideLayout", "../slideLayouts/slideLayout1.xml"}, [2]string{"theme", "../theme/theme1.xml"})},
		part{"ppt/slideLayouts/slideLayout1.xml", `<p:sldLayout ` + slideNS + ` type="blank"><p:cSld name="Blank"><p:spTree>` + groupShape + `</p:spTree></p:cSld></p:sldLayout>`},
		part{"ppt/slideLayouts/_rels/slideLayout1.xml.rels", rels([2]string{"slideMaster", "../slideMasters/slideMaster1.xml"})},
		part{"ppt/theme/theme1.xml", theme()},
	), nil
}
