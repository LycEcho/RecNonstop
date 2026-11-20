package infer

import (
	"context"
	"fmt"
	"strings"
)

// AskSource is one numbered transcript excerpt supplied to the answering model.
// Index matches the [n] marker the model must cite; the API layer keeps the
// job id and timestamp so the answer can link back to the original audio.
type AskSource struct {
	Index   int     `json:"index"`
	JobID   string  `json:"job_id"`
	Start   float64 `json:"start"`
	Speaker string  `json:"speaker,omitempty"`
	Text    string  `json:"text"`
}

// Asker answers a question strictly from the given numbered sources.
type Asker interface {
	Ask(ctx context.Context, question string, sources []AskSource) (string, error)
}

const askSystemPrompt = "你是录音问答助手。只根据下面给出的录音片段回答问题。" +
	"每条片段前有 [编号]。回答里每用到一条材料，就在那句话末尾标上对应的 [编号]。" +
	"材料里没有的内容就直说“没有记录到”，不要编造、不要推测、不要补充常识。" +
	"声音标签（如语音、音乐）只是辅助线索，不代表场景、身份或事件真实性。" +
	"只输出答案本身，不要解释你怎么做的。"

// buildAskMaterial renders numbered sources into grounded context.
func buildAskMaterial(sources []AskSource) string {
	var b strings.Builder
	for _, s := range sources {
		fmt.Fprintf(&b, "[%d] %s：%s\n", s.Index, clockLabel(s.Start), strings.TrimSpace(s.Text))
	}
	return b.String()
}

func clockLabel(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	s := int(seconds)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// Ask answers from sources only. It uses the same JSON-free chat path as
// rewriting, so the local model returns plain text suitable for [n] markers.
func (c *LMStudio) Ask(ctx context.Context, question string, sources []AskSource) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", fmt.Errorf("empty question")
	}
	if len(sources) == 0 {
		return "没有记录到相关内容的录音。", nil
	}
	hostWake(ctx, c.WakeURL, c.WakeToken)
	stopAlive := hostKeepAlive(ctx, c.TouchURL, c.WakeToken)
	defer stopAlive()

	user := "问题：" + question + "\n\n录音片段：\n" + buildAskMaterial(sources)
	// jsonMode=false: a JSON envelope would wrap the answer and break inline
	// [n] citations. chatOnce still reports truncation at the token limit.
	out, err := c.chatOnce(ctx, askSystemPrompt, user, c.MaxTokens, false)
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "", fmt.Errorf("ask: empty answer")
	}
	return out, nil
}
