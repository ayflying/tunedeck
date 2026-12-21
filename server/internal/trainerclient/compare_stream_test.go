package trainerclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCompareStreamBeforeCompletion(t *testing.T) {
	seen := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"type":"delta","side":"base","field":"thinking","text":"分析"}`)
		w.(http.Flusher).Flush()
		// 在收到第一段的回执前不发送最终结果，防止退化为整包读取。
		select {
		case <-seen:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintln(w, `{"type":"done","result":{"base":{"thinking":"分析","reply":"回答"}}}`)
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := New(s.URL, "").CompareStream(ctx, CompareRunRequest{}, func(d CompareDelta) error {
		if d.Text != "分析" || d.Field != "thinking" || d.Side != "base" {
			t.Fatalf("错误分区：%+v", d)
		}
		close(seen)
		return nil
	})
	if err != nil || res.Base == nil || res.Base.Thinking != "分析" || res.Base.Reply != "回答" {
		t.Fatalf("结果异常：%+v %v", res, err)
	}
}

func TestCompareStreamRejectsIncompleteResult(t *testing.T) {
	for _, frame := range []string{"", `{"type":"error","message":"显存不足"}`, `{"type":"done"}`, `{"type":`} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, frame) }))
		_, err := New(s.URL, "").CompareStream(context.Background(), CompareRunRequest{}, nil)
		s.Close()
		if err == nil {
			t.Errorf("未识别异常流：%s", frame)
		}
	}
}
