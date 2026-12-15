package permission

import (
	"errors"
	"strings"
)

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}
type QuestionPrompt struct {
	Header   string           `json:"header"`
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options"`
	Multiple bool             `json:"multiple"`
}

func ValidateQuestions(q []QuestionPrompt) error {
	if len(q) < 1 || len(q) > 5 {
		return errors.New("需要 1–5 个问题")
	}
	for _, x := range q {
		if strings.TrimSpace(x.Header) == "" || len(x.Header) > 160 || strings.TrimSpace(x.Question) == "" || len(x.Question) > 2000 || len(x.Options) < 1 || len(x.Options) > 8 {
			return errors.New("问题字段或选项数量无效")
		}
		seen := map[string]bool{}
		for _, o := range x.Options {
			if strings.TrimSpace(o.Label) == "" || len(o.Label) > 200 || len(o.Description) > 1000 || seen[o.Label] {
				return errors.New("选项无效或重复")
			}
			seen[o.Label] = true
		}
	}
	return nil
}
func ValidateAnswers(q []QuestionPrompt, a [][]string) error {
	if len(q) != len(a) {
		return errors.New("回答数量不匹配")
	}
	for i, row := range a {
		if len(row) < 1 || len(row) > 9 || (!q[i].Multiple && len(row) != 1) {
			return errors.New("回答数量无效")
		}
		for _, v := range row {
			if strings.TrimSpace(v) == "" || len(v) > 4000 {
				return errors.New("回答为空或过长")
			}
		}
	}
	return nil
}
