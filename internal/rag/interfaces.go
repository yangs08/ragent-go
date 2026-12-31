package rag

import (
	"context"

	"ragent-go/internal/define"
)

// SearchChannel 抽象单条混合检索通道（向量 / 关键词 / 知识图谱 / 联网搜索）。
type SearchChannel interface {
	Name() string
	Type() define.ChannelType
	Enabled(req define.SearchRequest) bool
	Search(ctx context.Context, req define.SearchRequest) ([]define.RetrievedChunk, error)
}

// PostProcessor 抽象检索后处理责任链节点（去重 / RRF 融合 / Rerank / 证据相关性闸门）。
type PostProcessor interface {
	Name() string
	Process(ctx context.Context, req define.SearchRequest, chunks []define.RetrievedChunk) ([]define.RetrievedChunk, error)
}

// KnowledgeSearcher 是 RAG 域向 v1 Workflow 与 v2 Agent search_knowledge 工具暴露的唯一检索边界。
type KnowledgeSearcher interface {
	Search(ctx context.Context, req define.SearchRequest) ([]define.RetrievedChunk, error)
}
