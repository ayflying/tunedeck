package trainerclient

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"

	"github.com/gogf/gf/v2/errors/gerror"
)

// CompareDelta 仅传递单侧新增文本，不透传训练器的内部路径。
type CompareDelta struct {
	Type  string `json:"type"`
	Side  string `json:"side"`
	Field string `json:"field"`
	Text  string `json:"text"`
}

func (c *Client) CompareStream(ctx context.Context, req CompareRunRequest, emit func(CompareDelta) error) (*CompareRunResp, error) {
	resp, err := c.sendJSON(ctx, c.compareCli, http.MethodPost, "/compare/stream", req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, decodeResponse(resp, nil)
	}

	// 按行读取，直至收到明确的完成事件；断流不能当成正常结束写入对话历史。
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, 4<<20)
	for scanner.Scan() {
		var event struct {
			CompareDelta
			Result  *CompareRunResp `json:"result"`
			Message string          `json:"message"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return nil, gerror.Wrap(err, "解析推理数据失败")
		}
		switch event.Type {
		case "delta":
			if (event.Side != "base" && event.Side != "tuned") || (event.Field != "thinking" && event.Field != "reply") {
				return nil, gerror.New("推理数据分区无效")
			}
			if err := emit(event.CompareDelta); err != nil {
				return nil, err
			}
		case "done":
			if event.Result == nil {
				return nil, gerror.New("缺少推理结果")
			}
			return event.Result, nil
		case "error":
			return nil, gerror.Newf("推理失败：%s", event.Message)
		default:
			return nil, gerror.New("未知的推理事件")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, gerror.Wrap(err, "读取推理流失败")
	}
	return nil, gerror.New("训练器连接提前中断，请重试")
}
