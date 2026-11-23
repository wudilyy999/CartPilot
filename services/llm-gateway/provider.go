package llmgateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type Provider struct{ Client *http.Client }

// ProviderError 仅表示上游返回非 200 状态。网络代理的 5xx 不能证明上游尚未计费。
type ProviderError struct{ Status int }

func (e *ProviderError) Error() string { return fmt.Sprintf("llm: 提供方返回 HTTP %d", e.Status) }

// ReadSSE 同时用于上游 OpenAI 与内部流。支持 CRLF、多行 data 与最终 [DONE]。
func ReadSSE(r io.Reader, consume func(string) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 2*1024*1024)
	var lines []string
	for s.Scan() {
		line := s.Text()
		if line == "" {
			if len(lines) > 0 {
				if err := consume(strings.Join(lines, "\n")); err != nil {
					return err
				}
				lines = nil
			}
		} else if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if len(lines) > 0 {
		return consume(strings.Join(lines, "\n"))
	}
	return nil
}

func (p *Provider) Stream(ctx context.Context, c Endpoint, in Request, emit func(Chunk) error) (*Usage, error) {
	body, err := json.Marshal(struct {
		Model     string          `json:"model"`
		Messages  []Message       `json:"messages"`
		Tools     []Tool          `json:"tools,omitempty"`
		Stream    bool            `json:"stream"`
		Options   map[string]bool `json:"stream_options"`
		MaxTokens int             `json:"max_tokens"`
	}{c.Model, in.Messages, in.Tools, true, map[string]bool{"include_usage": true}, in.MaxTokens})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, &ProviderError{Status: resp.StatusCode}
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return nil, fmt.Errorf("llm: 提供方未返回 SSE")
	}
	var usage *Usage
	done, finished := false, false
	err = ReadSSE(resp.Body, func(data string) error {
		if done {
			return fmt.Errorf("llm: DONE 后仍收到数据")
		}
		if data == "[DONE]" {
			done = true
			return nil
		}
		var envelope struct {
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &envelope); err != nil {
			return err
		}
		if len(envelope.Error) > 0 {
			return fmt.Errorf("llm: 提供方流内错误")
		}
		var chunk Chunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return err
		}
		for _, choice := range chunk.Choices {
			if choice.Index != 0 {
				return fmt.Errorf("llm: 只允许一个候选")
			}
			if choice.FinishReason != nil {
				finished = true
			}
		}
		if chunk.Usage != nil {
			if err := ValidateUsage(chunk.Usage); err != nil {
				return err
			}
			usage = chunk.Usage
		}
		return emit(chunk)
	})
	if err != nil {
		return usage, err
	}
	if !done || !finished {
		return usage, fmt.Errorf("llm: 提供方流未完整结束")
	}
	if err := ValidateUsage(usage); err != nil {
		return nil, err
	}
	return usage, nil
}
