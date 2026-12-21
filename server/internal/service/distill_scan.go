package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/os/gcache"
)

const distillBatchSize = 12

// 只保留截取后的证据计划，不缓存原文件、用户补充介绍或 AI 结果。
var distillPlans = gcache.New(8)

type distillFile struct {
	Name, Path, Format string
	Size, Modified     int64
}

type distillPlan struct {
	scan     DistillScan
	evidence []DistillEvidence
}

func (s *DatasetService) ScanDistill(ctx context.Context, userID int64, in DistillInput) (*DistillScan, error) {
	p, err := s.distillPlan(ctx, userID, in)
	if err != nil {
		return nil, err
	}
	result := p.scan
	result.Warnings = slices.Clone(result.Warnings)
	return &result, nil
}

func (s *DatasetService) distillEvidence(ctx context.Context, userID int64, in DistillInput) ([]DistillEvidence, error) {
	p, err := s.distillPlan(ctx, userID, in)
	if err != nil {
		return nil, err
	}
	return p.batch(in.Batch), nil
}

func (p *distillPlan) batch(batch int) []DistillEvidence {
	// 先覆盖全部不同的来源行，仅当资料少于计划时才循环复用，不在单批内重复。
	var out []DistillEvidence
	for i := range min(len(p.evidence), distillBatchSize) {
		out = append(out, p.evidence[(batch*distillBatchSize+i)%len(p.evidence)])
	}
	return out
}

func (s *DatasetService) distillPlan(ctx context.Context, userID int64, in DistillInput) (*distillPlan, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	// 即使缓存命中也必须逐项重新验证归属，删除数据集后不可再取样。
	var files []distillFile
	for _, id := range in.DatasetIDs {
		ds, err := s.GetForUser(ctx, userID, id)
		if err != nil {
			return nil, err
		}
		path, err := safeJoin(s.cfg.DataDir, ds.RelPath)
		if err != nil {
			return nil, err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, gerror.NewCodef(gcode.CodeNotFound, "数据集 %s 文件不可用", ds.Name)
		}
		files = append(files, distillFile{ds.Name, path, ds.Format, info.Size(), info.ModTime().UnixNano()})
	}
	key, err := json.Marshal([]any{userID, in.DatasetIDs, files, in.Project, in.Aliases, in.Target})
	if err != nil {
		return nil, gerror.Wrap(err, "构建扫描标识失败")
	}
	v, err := distillPlans.GetOrSetFunc(ctx, string(key), func(ctx context.Context) (any, error) {
		return buildDistillPlan(ctx, files, in)
	}, 15*time.Minute)
	if err != nil {
		return nil, err
	}
	return v.Val().(*distillPlan), nil
}

// 每个数据集按「定义、名称、其他」分层做固定种子的蓄水池抽样，避免只读文件头。
type distillPool struct {
	seen  int
	items []DistillEvidence
}

func (p *distillPool) offer(rng *rand.Rand, limit int, source, text string, hit int) {
	p.seen++
	index := len(p.items)
	if index == limit {
		index = rng.IntN(p.seen)
		if index >= limit {
			return
		}
	} else {
		p.items = append(p.items, DistillEvidence{})
	}
	// 以命中点为中心留出上文，避免长源码截断真正的定义。每批最多 12 × 1000 字。
	start := hit
	for i := 0; start > 0 && i < 250; i++ {
		_, n := utf8.DecodeLastRuneInString(text[:start])
		start -= n
	}
	end := start
	for i := 0; end < len(text) && i < 1000; i++ {
		_, n := utf8.DecodeRuneInString(text[end:])
		end += n
	}
	p.items[index] = DistillEvidence{Source: source, Text: strings.Clone(text[start:end])}
}

func buildDistillPlan(ctx context.Context, files []distillFile, in DistillInput) (*distillPlan, error) {
	var (
		plan   = &distillPlan{}
		scan   = &plan.scan
		groups = make([][]DistillEvidence, len(files))
		names  []string
	)
	scan.Batches = (in.Target + 9) / 10
	limit := scan.Batches * distillBatchSize
	for _, name := range append([]string{in.Project}, in.Aliases...) {
		var parts []string
		for _, r := range name {
			if !strings.ContainsRune(" \t_-", r) {
				parts = append(parts, regexp.QuoteMeta(string(r)))
			}
		}
		if len(parts) == 0 {
			parts = []string{regexp.QuoteMeta(name)}
		}
		names = append(names, strings.Join(parts, `[ \t_-]*`))
	}
	pattern := `(?i)(?:` + strings.Join(names, "|") + `)`
	nameRE := regexp.MustCompile(pattern)
	definitionRE := regexp.MustCompile(pattern + `[ \t」》】]*([是为][ \t]*[^什否谁？?\s]|is\s+[^?\s]|(?:项目)?(?:简介|介绍|概述)[:：\s]+\S)`)
	for i, file := range files {
		items, err := scanDistillFile(ctx, file, i, limit, nameRE, definitionRE, scan)
		if err != nil {
			return nil, err
		}
		groups[i] = items
	}
	// 轮流取各数据集的下一条，较小的数据集用完后自动分配剩余名额。
	scan.Sampled = min(scan.Rows, limit)
	for i := 0; len(plan.evidence) < scan.Sampled; i++ {
		for _, items := range groups {
			if i < len(items) && len(plan.evidence) < scan.Sampled {
				plan.evidence = append(plan.evidence, items[i])
			}
		}
	}
	scan.Warnings = []string{}
	if scan.Rows == 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "数据集中没有可用文本或问答")
	}
	if scan.Hits == 0 {
		scan.Warnings = append(scan.Warnings, "未匹配项目名或别名，请核对名称并补充别名。")
	} else if scan.Hits*100 < scan.Rows {
		scan.Warnings = append(scan.Warnings, "项目名称命中率不足 1%，建议补充项目与模块的关联说明。")
	}
	if scan.Definitions == 0 {
		scan.Warnings = append(scan.Warnings, "未匹配到直接定义句式，建议补充经确认的项目介绍。")
	}
	if scan.QA == 0 {
		scan.Warnings = append(scan.Warnings, "未发现完整的监督问答样本，建议生成并审核项目问答。")
	}
	if scan.Rows < limit {
		scan.Warnings = append(scan.Warnings, "可用样本较少，生成的问题可能重复，建议适当下调目标题数。")
	}
	return plan, nil
}

func scanDistillFile(ctx context.Context, file distillFile, index, limit int, name, definition *regexp.Regexp, scan *DistillScan) ([]DistillEvidence, error) {
	f, err := os.Open(file.Path)
	if err != nil {
		return nil, gerror.Wrapf(err, "读取数据集 %s 失败", file.Name)
	}
	defer f.Close()
	var (
		pools [3]distillPool
		rng   = rand.New(rand.NewPCG(1, uint64(index)))
		r     = bufio.NewScanner(f)
	)
	r.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for line := 1; r.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw := bytes.TrimSpace(r.Bytes())
		if len(raw) == 0 {
			continue
		}
		text, qa := distillRow(raw, file.Format)
		if text == "" {
			continue
		}
		scan.Rows++
		if qa {
			scan.QA++
		}
		tier, hit := 2, 0
		if loc := name.FindStringIndex(text); loc != nil {
			scan.Hits++
			tier, hit = 1, loc[0]
			if def := definition.FindStringIndex(text); def != nil {
				scan.Definitions++
				tier, hit = 0, def[0]
			}
		}
		pools[tier].offer(rng, limit, fmt.Sprintf("%s（数据集%d）第%d行", file.Name, index+1, line), text, hit)
	}
	if err := r.Err(); err != nil {
		return nil, gerror.Wrapf(err, "扫描数据集 %s 失败", file.Name)
	}
	var items []DistillEvidence
	for _, pool := range pools {
		items = append(items, pool.items[:min(len(pool.items), limit-len(items))]...)
	}
	return items, nil
}

func distillRow(raw []byte, format string) (string, bool) {
	if format == "text" {
		var row struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &row) != nil {
			return "", false
		}
		return strings.TrimSpace(row.Text), false
	}
	if format != "messages" {
		var ok bool
		if raw, ok = convertSFTLineToMessages(raw, format); !ok {
			return "", false
		}
	}
	var row struct {
		Messages []ChatMessage `json:"messages"`
	}
	if json.Unmarshal(raw, &row) != nil {
		return "", false
	}
	var text strings.Builder
	var user, qa bool
	for _, m := range row.Messages {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		switch m.Role {
		case "user":
			user = true
		case "assistant":
			qa = qa || user
		case "system":
		default:
			continue
		}
		fmt.Fprintf(&text, "%s: %s\n", m.Role, content)
	}
	return strings.TrimSpace(text.String()), qa
}
