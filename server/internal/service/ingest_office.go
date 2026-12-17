package service

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// 办公文档常内嵌高分辨率图片，原始文件上限放宽到 50MB，解析时仅读取纯文本 XML 并限制单 XML 体积防 ZIP 炸弹。
	maxSingleOfficeBytes   = 50 * 1024 * 1024
	maxOfficeXMLEntryBytes = 16 * 1024 * 1024
	maxExcelSheetRows      = 20000
)

var (
	officeExtensions = map[string]bool{
		".docx": true,
		".xlsx": true,
		".xlsm": true,
		".pptx": true,
	}
	legacyOfficeExtensions = map[string]bool{
		".doc": true,
		".xls": true,
		".ppt": true,
	}
	reSlideNumber   = regexp.MustCompile(`(?i)slide(\d+)\.xml$`)
	reSheetNumber   = regexp.MustCompile(`(?i)sheet(\d+)\.xml$`)
	reHeadingDigits = regexp.MustCompile(`(\d+)`)
)

func isOfficeFile(relPath string) bool {
	return officeExtensions[strings.ToLower(path.Ext(relPath))]
}

func isLegacyOfficeFile(relPath string) bool {
	return legacyOfficeExtensions[strings.ToLower(path.Ext(relPath))]
}

// extractOfficeDocument 从 OOXML 办公文档（.docx / .xlsx / .xlsm / .pptx）中提取结构化 Markdown 文本。
// 全程基于 Go 标准库 archive/zip + encoding/xml，无需 LibreOffice 等外部重依赖，可直接用于 PT 或 SFT 切片。
func extractOfficeDocument(relPath string, raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", fmt.Errorf("解析办公文档压缩包失败: %w", err)
	}
	entryMap := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		clean := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, "\\", "/")), "/")
		entryMap[clean] = f
	}

	ext := strings.ToLower(path.Ext(relPath))
	switch ext {
	case ".docx":
		return extractDocxText(entryMap)
	case ".xlsx", ".xlsm":
		return extractXlsxText(entryMap)
	case ".pptx":
		return extractPptxText(entryMap)
	default:
		return "", fmt.Errorf("不支持的办公文档扩展名: %s", ext)
	}
}

func readZipEntryLimited(f *zip.File, limit int64) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

// ---------------------------------------------------------------------------
// Word (.docx) 提取：保留阅读顺序、标题层级、普通段落、表格与脚注
// ---------------------------------------------------------------------------

func extractDocxText(entries map[string]*zip.File) (string, error) {
	docFile := entries["word/document.xml"]
	if docFile == nil {
		return "", fmt.Errorf("缺少 word/document.xml")
	}
	raw, err := readZipEntryLimited(docFile, maxOfficeXMLEntryBytes)
	if err != nil {
		return "", err
	}
	blocks, err := parseWordBodyBlocks(raw)
	if err != nil {
		return "", err
	}

	// 附带提取脚注，避免技术/制度文档中的补充说明丢失。
	if fnFile := entries["word/footnotes.xml"]; fnFile != nil {
		if fnRaw, fnErr := readZipEntryLimited(fnFile, maxOfficeXMLEntryBytes); fnErr == nil {
			if fnBlocks, _ := parseWordBodyBlocks(fnRaw); len(fnBlocks) > 0 {
				blocks = append(blocks, "## 脚注补充")
				blocks = append(blocks, fnBlocks...)
			}
		}
	}
	return strings.TrimSpace(strings.Join(blocks, "\n\n")), nil
}

func parseWordBodyBlocks(raw []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var blocks []string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "p":
			pText, headingLevel, pErr := decodeWordParagraph(dec)
			if pErr != nil {
				return nil, pErr
			}
			pText = strings.TrimSpace(pText)
			if pText == "" {
				continue
			}
			if headingLevel >= 1 && headingLevel <= 6 {
				blocks = append(blocks, strings.Repeat("#", headingLevel)+" "+pText)
			} else {
				blocks = append(blocks, pText)
			}
		case "tbl":
			tblText, tErr := decodeWordTable(dec)
			if tErr != nil {
				return nil, tErr
			}
			if tblText != "" {
				blocks = append(blocks, tblText)
			}
		}
	}
	return blocks, nil
}

func decodeWordParagraph(dec *xml.Decoder) (string, int, error) {
	var (
		buf          strings.Builder
		headingLevel int
		depth        = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return buf.String(), headingLevel, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "pStyle":
				for _, attr := range t.Attr {
					if attr.Name.Local == "val" {
						if lvl := parseHeadingLevel(attr.Value); lvl > 0 {
							headingLevel = lvl
						}
					}
				}
			case "t":
				var txt string
				if err := dec.DecodeElement(&txt, &t); err == nil {
					buf.WriteString(txt)
				}
				depth--
			case "tab":
				buf.WriteByte('\t')
			case "br", "cr":
				buf.WriteByte('\n')
			}
		case xml.EndElement:
			depth--
		}
	}
	return buf.String(), headingLevel, nil
}

func decodeWordTable(dec *xml.Decoder) (string, error) {
	var (
		rows  [][]string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tr" {
				row, rErr := decodeWordTableRow(dec)
				if rErr != nil {
					return "", rErr
				}
				depth--
				if hasNonEmptyCell(row) {
					rows = append(rows, row)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return renderMarkdownTable(rows), nil
}

func decodeWordTableRow(dec *xml.Decoder) ([]string, error) {
	var (
		cells []string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tc" {
				cell, cErr := decodeWordTableCell(dec)
				if cErr != nil {
					return nil, cErr
				}
				depth--
				cells = append(cells, cell)
			}
		case xml.EndElement:
			depth--
		}
	}
	return cells, nil
}

func decodeWordTableCell(dec *xml.Decoder) (string, error) {
	var (
		parts []string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "p" {
				txt, _, pErr := decodeWordParagraph(dec)
				if pErr != nil {
					return "", pErr
				}
				depth--
				if s := strings.TrimSpace(txt); s != "" {
					parts = append(parts, s)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return strings.Join(parts, " "), nil
}

func parseHeadingLevel(styleVal string) int {
	v := strings.TrimSpace(strings.ToLower(styleVal))
	if v == "" {
		return 0
	}
	if v == "title" || v == "标题" {
		return 1
	}
	if strings.Contains(v, "heading") || strings.Contains(v, "标题") || isPureDigitLevel(v) {
		if m := reHeadingDigits.FindStringSubmatch(v); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 6 {
				return n
			}
		}
	}
	return 0
}

func isPureDigitLevel(s string) bool {
	return len(s) == 1 && s[0] >= '1' && s[0] <= '6'
}

// ---------------------------------------------------------------------------
// Excel (.xlsx / .xlsm) 提取：按工作表顺序还原表名、列对齐与 Markdown 表格
// ---------------------------------------------------------------------------

type xlsxSheetRef struct {
	Name   string
	Target string
}

func extractXlsxText(entries map[string]*zip.File) (string, error) {
	sharedStrings := parseXlsxSharedStrings(entries["xl/sharedStrings.xml"])
	sheets := resolveXlsxSheets(entries)
	if len(sheets) == 0 {
		return "", fmt.Errorf("未在 Excel 工作簿中找到可读工作表")
	}

	var sections []string
	for _, sh := range sheets {
		f := entries[sh.Target]
		if f == nil {
			continue
		}
		raw, err := readZipEntryLimited(f, maxOfficeXMLEntryBytes)
		if err != nil {
			continue
		}
		rows, err := parseXlsxWorksheetRows(raw, sharedStrings)
		if err != nil || len(rows) == 0 {
			continue
		}
		tableText := renderMarkdownTable(rows)
		if tableText == "" {
			continue
		}
		sections = append(sections, fmt.Sprintf("## 工作表：%s\n\n%s", sh.Name, tableText))
	}
	return strings.TrimSpace(strings.Join(sections, "\n\n")), nil
}

func parseXlsxSharedStrings(f *zip.File) []string {
	if f == nil {
		return nil
	}
	raw, err := readZipEntryLimited(f, maxOfficeXMLEntryBytes)
	if err != nil {
		return nil
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var list []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "si" {
			continue
		}
		list = append(list, decodeConcatTextInElement(dec, "t"))
	}
	return list
}

func resolveXlsxSheets(entries map[string]*zip.File) []xlsxSheetRef {
	relTargets := make(map[string]string)
	if relFile := entries["xl/_rels/workbook.xml.rels"]; relFile != nil {
		if raw, err := readZipEntryLimited(relFile, maxOfficeXMLEntryBytes); err == nil {
			var rels struct {
				Items []struct {
					ID     string `xml:"Id,attr"`
					Target string `xml:"Target,attr"`
				} `xml:"Relationship"`
			}
			if xml.Unmarshal(raw, &rels) == nil {
				for _, item := range rels.Items {
					target := strings.TrimPrefix(strings.ReplaceAll(item.Target, "\\", "/"), "/")
					if !strings.HasPrefix(target, "xl/") {
						target = path.Clean("xl/" + target)
					}
					relTargets[item.ID] = target
				}
			}
		}
	}

	var sheets []xlsxSheetRef
	if wbFile := entries["xl/workbook.xml"]; wbFile != nil {
		if raw, err := readZipEntryLimited(wbFile, maxOfficeXMLEntryBytes); err == nil {
			dec := xml.NewDecoder(bytes.NewReader(raw))
			for {
				tok, err := dec.Token()
				if err != nil {
					break
				}
				se, ok := tok.(xml.StartElement)
				if !ok || se.Name.Local != "sheet" {
					continue
				}
				var name, rID string
				for _, attr := range se.Attr {
					switch attr.Name.Local {
					case "name":
						name = strings.TrimSpace(attr.Value)
					case "id":
						rID = strings.TrimSpace(attr.Value)
					}
				}
				if target := relTargets[rID]; target != "" {
					if name == "" {
						name = path.Base(target)
					}
					sheets = append(sheets, xlsxSheetRef{Name: name, Target: target})
				}
			}
		}
	}

	if len(sheets) > 0 {
		return sheets
	}

	// 兜底：若缺少 workbook.xml 或 rels，按数字序扫描 xl/worksheets/sheet*.xml。
	var names []string
	for k := range entries {
		if strings.HasPrefix(k, "xl/worksheets/") && strings.HasSuffix(k, ".xml") {
			names = append(names, k)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		return extractTrailingIndex(names[i], reSheetNumber) < extractTrailingIndex(names[j], reSheetNumber)
	})
	for idx, k := range names {
		sheets = append(sheets, xlsxSheetRef{
			Name:   fmt.Sprintf("Sheet%d", idx+1),
			Target: k,
		})
	}
	return sheets
}

func parseXlsxWorksheetRows(raw []byte, sharedStrings []string) ([][]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var rows [][]string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "row" {
			continue
		}
		if len(rows) >= maxExcelSheetRows {
			break
		}
		row, rErr := decodeXlsxRow(dec, sharedStrings)
		if rErr != nil {
			return nil, rErr
		}
		if hasNonEmptyCell(row) {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func decodeXlsxRow(dec *xml.Decoder, sharedStrings []string) ([]string, error) {
	var (
		cells   []string
		nextCol = 0
		depth   = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "c" {
				var cellRef, cellType string
				for _, attr := range t.Attr {
					switch attr.Name.Local {
					case "r":
						cellRef = attr.Value
					case "t":
						cellType = attr.Value
					}
				}
				colIdx := nextCol
				if parsed := parseExcelColIndex(cellRef); parsed >= 0 {
					colIdx = parsed
				}
				val, cErr := decodeXlsxCellValue(dec, cellType, sharedStrings)
				if cErr != nil {
					return nil, cErr
				}
				depth--
				if colIdx >= 0 && colIdx < 256 {
					for len(cells) <= colIdx {
						cells = append(cells, "")
					}
					cells[colIdx] = val
					nextCol = colIdx + 1
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return trimTrailingEmptyCells(cells), nil
}

func decodeXlsxCellValue(dec *xml.Decoder, cellType string, sharedStrings []string) (string, error) {
	var (
		rawVal    string
		inlineVal strings.Builder
		depth     = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "v":
				var v string
				if err := dec.DecodeElement(&v, &t); err == nil {
					rawVal = v
				}
				depth--
			case "t":
				var txt string
				if err := dec.DecodeElement(&txt, &t); err == nil {
					inlineVal.WriteString(txt)
				}
				depth--
			}
		case xml.EndElement:
			depth--
		}
	}

	switch cellType {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(rawVal))
		if err == nil && idx >= 0 && idx < len(sharedStrings) {
			return strings.TrimSpace(sharedStrings[idx]), nil
		}
		return "", nil
	case "inlineStr":
		return strings.TrimSpace(inlineVal.String()), nil
	case "b":
		if strings.TrimSpace(rawVal) == "1" {
			return "TRUE", nil
		}
		return "FALSE", nil
	default:
		if rawVal != "" {
			return strings.TrimSpace(rawVal), nil
		}
		return strings.TrimSpace(inlineVal.String()), nil
	}
}

func parseExcelColIndex(cellRef string) int {
	if cellRef == "" {
		return -1
	}
	col := 0
	found := false
	for i := 0; i < len(cellRef); i++ {
		ch := cellRef[i]
		if ch >= 'A' && ch <= 'Z' {
			col = col*26 + int(ch-'A'+1)
			found = true
		} else if ch >= 'a' && ch <= 'z' {
			col = col*26 + int(ch-'a'+1)
			found = true
		} else {
			break
		}
	}
	if !found {
		return -1
	}
	return col - 1
}

// ---------------------------------------------------------------------------
// PowerPoint (.pptx) 提取：按页码顺序提取正文段落、表格与演讲者备注
// ---------------------------------------------------------------------------

func extractPptxText(entries map[string]*zip.File) (string, error) {
	var slidePaths []string
	for k := range entries {
		if strings.HasPrefix(k, "ppt/slides/slide") && strings.HasSuffix(k, ".xml") {
			slidePaths = append(slidePaths, k)
		}
	}
	if len(slidePaths) == 0 {
		return "", fmt.Errorf("未在 PPT 文档中找到幻灯片页面")
	}
	sort.Slice(slidePaths, func(i, j int) bool {
		return extractTrailingIndex(slidePaths[i], reSlideNumber) < extractTrailingIndex(slidePaths[j], reSlideNumber)
	})

	var sections []string
	for idx, sp := range slidePaths {
		raw, err := readZipEntryLimited(entries[sp], maxOfficeXMLEntryBytes)
		if err != nil {
			continue
		}
		body, err := parseDrawingMLBlocks(raw)
		if err != nil {
			continue
		}
		notes := extractSlideNotes(entries, sp)
		if body == "" && notes == "" {
			continue
		}

		slideNum := extractTrailingIndex(sp, reSlideNumber)
		if slideNum <= 0 {
			slideNum = idx + 1
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("## 第 %d 页\n", slideNum))
		if body != "" {
			sb.WriteString("\n")
			sb.WriteString(body)
		}
		if notes != "" {
			sb.WriteString("\n\n> 演讲备注：")
			sb.WriteString(strings.ReplaceAll(notes, "\n", "\n> "))
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
	}
	return strings.TrimSpace(strings.Join(sections, "\n\n")), nil
}

func extractSlideNotes(entries map[string]*zip.File, slidePath string) string {
	base := path.Base(slidePath)
	relsPath := "ppt/slides/_rels/" + base + ".rels"
	notePath := ""
	if relFile := entries[relsPath]; relFile != nil {
		if raw, err := readZipEntryLimited(relFile, maxOfficeXMLEntryBytes); err == nil {
			var rels struct {
				Items []struct {
					Type   string `xml:"Type,attr"`
					Target string `xml:"Target,attr"`
				} `xml:"Relationship"`
			}
			if xml.Unmarshal(raw, &rels) == nil {
				for _, item := range rels.Items {
					if strings.Contains(strings.ToLower(item.Type), "notesslide") {
						notePath = strings.TrimPrefix(path.Clean("/ppt/slides/"+strings.ReplaceAll(item.Target, "\\", "/")), "/")
						break
					}
				}
			}
		}
	}
	if notePath == "" {
		slideNum := extractTrailingIndex(slidePath, reSlideNumber)
		if slideNum > 0 {
			candidate := fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", slideNum)
			if entries[candidate] != nil {
				notePath = candidate
			}
		}
	}
	if notePath == "" || entries[notePath] == nil {
		return ""
	}
	raw, err := readZipEntryLimited(entries[notePath], maxOfficeXMLEntryBytes)
	if err != nil {
		return ""
	}
	text, _ := parseDrawingMLBlocks(raw)
	return strings.TrimSpace(text)
}

func parseDrawingMLBlocks(raw []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var blocks []string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "tbl":
			tblText, tErr := decodeDrawingTable(dec)
			if tErr != nil {
				return "", tErr
			}
			if tblText != "" {
				blocks = append(blocks, tblText)
			}
		case "p":
			pText, pErr := decodeDrawingParagraph(dec)
			if pErr != nil {
				return "", pErr
			}
			if s := strings.TrimSpace(pText); s != "" {
				blocks = append(blocks, s)
			}
		}
	}
	return strings.TrimSpace(strings.Join(blocks, "\n")), nil
}

func decodeDrawingParagraph(dec *xml.Decoder) (string, error) {
	var (
		buf   strings.Builder
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return buf.String(), err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "t":
				var txt string
				if err := dec.DecodeElement(&txt, &t); err == nil {
					buf.WriteString(txt)
				}
				depth--
			case "br":
				buf.WriteByte('\n')
			}
		case xml.EndElement:
			depth--
		}
	}
	return buf.String(), nil
}

func decodeDrawingTable(dec *xml.Decoder) (string, error) {
	var (
		rows  [][]string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tr" {
				row, rErr := decodeDrawingTableRow(dec)
				if rErr != nil {
					return "", rErr
				}
				depth--
				if hasNonEmptyCell(row) {
					rows = append(rows, row)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return renderMarkdownTable(rows), nil
}

func decodeDrawingTableRow(dec *xml.Decoder) ([]string, error) {
	var (
		cells []string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "tc" {
				cell, cErr := decodeDrawingTableCell(dec)
				if cErr != nil {
					return nil, cErr
				}
				depth--
				cells = append(cells, cell)
			}
		case xml.EndElement:
			depth--
		}
	}
	return cells, nil
}

func decodeDrawingTableCell(dec *xml.Decoder) (string, error) {
	var (
		parts []string
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == "p" {
				txt, pErr := decodeDrawingParagraph(dec)
				if pErr != nil {
					return "", pErr
				}
				depth--
				if s := strings.TrimSpace(txt); s != "" {
					parts = append(parts, s)
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return strings.Join(parts, " "), nil
}

// ---------------------------------------------------------------------------
// 公共辅助函数：XML 文本拼接、Markdown 表格渲染与序号排序
// ---------------------------------------------------------------------------

func decodeConcatTextInElement(dec *xml.Decoder, textLocal string) string {
	var (
		buf   strings.Builder
		depth = 1
	)
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if t.Name.Local == textLocal {
				var txt string
				if err := dec.DecodeElement(&txt, &t); err == nil {
					buf.WriteString(txt)
				}
				depth--
			}
		case xml.EndElement:
			depth--
		}
	}
	return buf.String()
}

func renderMarkdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	colCount := 0
	for _, r := range rows {
		if len(r) > colCount {
			colCount = len(r)
		}
	}
	if colCount == 0 {
		return ""
	}

	var sb strings.Builder
	formatRow := func(r []string) {
		sb.WriteString("| ")
		for i := 0; i < colCount; i++ {
			cell := ""
			if i < len(r) {
				cell = sanitizeMarkdownCell(r[i])
			}
			if i > 0 {
				sb.WriteString(" | ")
			}
			sb.WriteString(cell)
		}
		sb.WriteString(" |\n")
	}

	formatRow(rows[0])
	sb.WriteString("| ")
	for i := 0; i < colCount; i++ {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString("---")
	}
	sb.WriteString(" |\n")
	for _, r := range rows[1:] {
		formatRow(r)
	}
	return strings.TrimSpace(sb.String())
}

func sanitizeMarkdownCell(s string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), "\r\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "|", `\|`)
	return cleaned
}

func hasNonEmptyCell(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return true
		}
	}
	return false
}

func trimTrailingEmptyCells(row []string) []string {
	end := len(row)
	for end > 0 && strings.TrimSpace(row[end-1]) == "" {
		end--
	}
	return row[:end]
}

func extractTrailingIndex(p string, re *regexp.Regexp) int {
	if m := re.FindStringSubmatch(p); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}
