package service

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func buildTestZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("创建 zip 条目 %s 失败: %v", name, err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatalf("写入 zip 条目 %s 失败: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	return buf.Bytes()
}

func makeSampleDocx(t *testing.T) []byte {
	t.Helper()
	return buildTestZipBytes(t, map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p>
      <w:pPr><w:pStyle w:val="Heading1"/></w:pPr>
      <w:r><w:t>项目研发规范</w:t></w:r>
    </w:p>
    <w:p>
      <w:r><w:t>所有接口统一返回 JSON，错误码由中间件封装。</w:t></w:r>
    </w:p>
    <w:tbl>
      <w:tr>
        <w:tc><w:p><w:r><w:t>模块</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>负责人</w:t></w:r></w:p></w:tc>
      </w:tr>
      <w:tr>
        <w:tc><w:p><w:r><w:t>鉴权服务</w:t></w:r></w:p></w:tc>
        <w:tc><w:p><w:r><w:t>安酱</w:t></w:r></w:p></w:tc>
      </w:tr>
    </w:tbl>
  </w:body>
</w:document>`,
		"word/footnotes.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:footnotes xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:footnote w:id="1">
    <w:p><w:r><w:t>仅适用于内部微服务接口。</w:t></w:r></w:p>
  </w:footnote>
</w:footnotes>`,
	})
}

func makeSampleXlsx(t *testing.T) []byte {
	t.Helper()
	return buildTestZipBytes(t, map[string]string{
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"
          xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="销售汇总" sheetId="1" r:id="rId1"/>
    <sheet name="区域配置" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Target="worksheets/sheet2.xml"/>
</Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <si><t>产品</t></si>
  <si><r><t>销售额</t></r></si>
  <si><t>TuneDeck Pro</t></si>
</sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="s"><v>0</v></c>
      <c r="B1" t="s"><v>1</v></c>
      <c r="C1" t="inlineStr"><is><t>是否达标</t></is></c>
    </row>
    <row r="2">
      <c r="A2" t="s"><v>2</v></c>
      <c r="B2"><v>98500</v></c>
      <c r="C2" t="b"><v>1</v></c>
    </row>
  </sheetData>
</worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1">
      <c r="A1" t="inlineStr"><is><t>城市</t></is></c>
      <c r="C1" t="inlineStr"><is><t>备注</t></is></c>
    </row>
    <row r="2">
      <c r="A2" t="inlineStr"><is><t>武汉</t></is></c>
      <c r="C2" t="inlineStr"><is><t>研发中心</t></is></c>
    </row>
  </sheetData>
</worksheet>`,
	})
}

func makeSamplePptx(t *testing.T) []byte {
	t.Helper()
	return buildTestZipBytes(t, map[string]string{
		"ppt/slides/slide1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"
       xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld><p:spTree>
    <p:sp><p:txBody>
      <a:p><a:r><a:t>季度技术规划</a:t></a:r></a:p>
      <a:p><a:r><a:t>目标：完成大模型私有化微调闭环</a:t></a:r></a:p>
    </p:txBody></p:sp>
  </p:spTree></p:cSld>
</p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide1.xml"/>
</Relationships>`,
		"ppt/notesSlides/notesSlide1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<p:notes xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"
         xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld><p:spTree>
    <p:sp><p:txBody>
      <a:p><a:r><a:t>重点强调 RTX 3090 显存优化与双数据集策略</a:t></a:r></a:p>
    </p:txBody></p:sp>
  </p:spTree></p:cSld>
</p:notes>`,
		"ppt/slides/slide2.xml": `<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"
       xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld><p:spTree>
    <p:graphicFrame><a:graphic><a:graphicData>
      <a:tbl>
        <a:tr>
          <a:tc><a:txBody><a:p><a:r><a:t>阶段</a:t></a:r></a:p></a:txBody></a:tc>
          <a:tc><a:txBody><a:p><a:r><a:t>里程碑</a:t></a:r></a:p></a:txBody></a:tc>
        </a:tr>
        <a:tr>
          <a:tc><a:txBody><a:p><a:r><a:t>Q1</a:t></a:r></a:p></a:txBody></a:tc>
          <a:tc><a:txBody><a:p><a:r><a:t>上线 PT+SFT 双模式</a:t></a:r></a:p></a:txBody></a:tc>
        </a:tr>
      </a:tbl>
    </a:graphicData></a:graphic></p:graphicFrame>
  </p:spTree></p:cSld>
</p:sld>`,
		"ppt/slides/slide10.xml": `<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"
       xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
  <p:cSld><p:spTree>
    <p:sp><p:txBody>
      <a:p><a:r><a:t>第十页总结</a:t></a:r></a:p>
    </p:txBody></p:sp>
  </p:spTree></p:cSld>
</p:sld>`,
	})
}

func TestExtractOfficeDocumentsDirectlyAndInZip(t *testing.T) {
	docxBytes := makeSampleDocx(t)
	xlsxBytes := makeSampleXlsx(t)
	pptxBytes := makeSamplePptx(t)

	// 1. 直接上传 Word / Excel / PPT 三类文件
	summary, err := collectFromUploads([]UploadedSourceFile{
		{Filename: "研发规范.docx", Content: docxBytes},
		{Filename: "季度销售.xlsx", Content: xlsxBytes},
		{Filename: "技术规划.pptx", Content: pptxBytes},
	})
	if err != nil {
		t.Fatalf("直接上传三类办公文档解析失败: %v", err)
	}
	if summary.TotalFiles != 3 {
		t.Fatalf("期望提取 3 份办公文档，实际: %d", summary.TotalFiles)
	}

	byPath := make(map[string]SourceDoc, len(summary.Docs))
	for _, d := range summary.Docs {
		byPath[d.Path] = d
	}

	wordDoc := byPath["研发规范.docx"]
	if !strings.Contains(wordDoc.Content, "# 项目研发规范") ||
		!strings.Contains(wordDoc.Content, "| 鉴权服务 | 安酱 |") ||
		!strings.Contains(wordDoc.Content, "仅适用于内部微服务接口") {
		t.Fatalf("Word 内容提取不符合预期:\n%s", wordDoc.Content)
	}

	excelDoc := byPath["季度销售.xlsx"]
	if !strings.Contains(excelDoc.Content, "## 工作表：销售汇总") ||
		!strings.Contains(excelDoc.Content, "| TuneDeck Pro | 98500 | TRUE |") ||
		!strings.Contains(excelDoc.Content, "## 工作表：区域配置") ||
		!strings.Contains(excelDoc.Content, "| 武汉 |  | 研发中心 |") {
		t.Fatalf("Excel 内容提取或列对齐不符合预期:\n%s", excelDoc.Content)
	}

	pptDoc := byPath["技术规划.pptx"]
	idxSlide2 := strings.Index(pptDoc.Content, "## 第 2 页")
	idxSlide10 := strings.Index(pptDoc.Content, "## 第 10 页")
	if idxSlide2 < 0 || idxSlide10 < 0 || idxSlide2 > idxSlide10 {
		t.Fatalf("PPT 页码未按数字序排列（第 2 页应在 第 10 页之前）:\n%s", pptDoc.Content)
	}
	if !strings.Contains(pptDoc.Content, "演讲备注：重点强调 RTX 3090") ||
		!strings.Contains(pptDoc.Content, "| Q1 | 上线 PT+SFT 双模式 |") {
		t.Fatalf("PPT 备注或表格提取不符合预期:\n%s", pptDoc.Content)
	}

	// 2. 打包进 ZIP 压缩包后同样可自动展开并提取
	var bundle bytes.Buffer
	zw := zip.NewWriter(&bundle)
	for name, data := range map[string][]byte{
		"docs/spec.docx":   docxBytes,
		"docs/report.xlsx": xlsxBytes,
		"docs/deck.pptx":   pptxBytes,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zipSummary, err := collectFromUploads([]UploadedSourceFile{
		{Filename: "office-bundle.zip", Content: bundle.Bytes()},
	})
	if err != nil {
		t.Fatalf("ZIP 内嵌办公文档解析失败: %v", err)
	}
	if zipSummary.TotalFiles != 3 {
		t.Fatalf("期望从 ZIP 提取 3 份办公文档，实际: %d", zipSummary.TotalFiles)
	}

	// 3. 单独上传旧版二进制 .doc 应返回明确的中文另存提示
	_, legacyErr := collectFromUploads([]UploadedSourceFile{
		{Filename: "旧文档.doc", Content: []byte{0xD0, 0xCF, 0x11, 0xE0, 0x00, 0x01}},
	})
	if legacyErr == nil || !strings.Contains(legacyErr.Error(), ".docx") {
		t.Fatalf("上传旧版 .doc 应返回明确另存提示，实际: %v", legacyErr)
	}
}
