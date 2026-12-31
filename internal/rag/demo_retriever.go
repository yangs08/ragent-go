package rag

import (
	"context"
	"sort"
	"strings"

	"github.com/cloudwego/eino/components/retriever"
	"github.com/cloudwego/eino/schema"
)

// NewDemoRetriever 返回实现 Eino retriever.Retriever 的本地演示检索器。
// 用于在接通真实 pgvector 混合检索前，贯通 rag -> agent/tool -> agent/engine 的标准主线。
func NewDemoRetriever() retriever.Retriever {
	return demoRetriever{}
}

type demoRetriever struct{}

func (demoRetriever) Retrieve(ctx context.Context, query string, opts ...retriever.Option) ([]*schema.Document, error) {
	entries := []struct {
		id, title, content string
		keywords           []string
	}{
		{
			id:       "demo-returns-v1",
			title:    "演示售后政策",
			content:  "仅供学习的演示政策：订单状态为 shipped 时，应先核实是否签收；状态为 delivered 时，可进一步收集商品是否拆封、签收日期等信息并提交人工审核。仅凭订单状态不能判断退款资格。本演示只解释流程，不执行退货申请或退款。",
			keywords: []string{"退货", "退款", "售后", "申请", "签收", "return", "refund"},
		},
		{
			id:       "demo-shipping-v1",
			title:    "演示物流政策",
			content:  "仅供学习的演示政策：shipped 表示已发货，delivered 表示已送达。订单状态不包含物流单号或预计到达时间，缺少这些信息时应明确说明，不能编造物流轨迹或送达日期。",
			keywords: []string{"物流", "发货", "配送", "送达", "shipping", "delivery"},
		},
	}

	query = strings.ToLower(strings.TrimSpace(query))
	var docs []*schema.Document
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		score := 0
		for _, term := range entry.keywords {
			if strings.Contains(query, term) {
				score++
			}
		}
		if score == 0 {
			continue
		}
		doc := &schema.Document{
			ID:       entry.id,
			Content:  entry.content,
			MetaData: map[string]any{"title": entry.title, "version": "demo-v1"},
		}
		docs = append(docs, doc.WithScore(float64(score)))
	}

	sort.SliceStable(docs, func(i, j int) bool { return docs[i].Score() > docs[j].Score() })
	options := retriever.GetCommonOptions(nil, opts...)
	if options.ScoreThreshold != nil {
		filtered := docs[:0]
		for _, doc := range docs {
			if doc.Score() >= *options.ScoreThreshold {
				filtered = append(filtered, doc)
			}
		}
		docs = filtered
	}
	if options.TopK != nil {
		count := max(0, *options.TopK)
		docs = docs[:min(len(docs), count)]
	}
	return docs, nil
}
