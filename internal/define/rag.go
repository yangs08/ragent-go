package define

// ChannelType 枚举混合检索通道类型，对齐 Ragent 多通道召回架构。
type ChannelType string

const (
	ChannelVector    ChannelType = "vector"
	ChannelKeyword   ChannelType = "keyword"
	ChannelGraph     ChannelType = "graph"
	ChannelWebSearch ChannelType = "web-search"
)

// RetrievalBudget 约束召回扇出、精排候选池与最终返回条数。
type RetrievalBudget struct {
	RecallLimit          int
	RerankCandidateLimit int
	FinalTopK            int
}

// SearchRequest 承载改写后的查询词、目标知识集合和检索预算。
type SearchRequest struct {
	Query       string
	Collections []string
	Budget      RetrievalBudget
}

// RetrievedChunk 表示召回并经过后处理的知识片段。
type RetrievedChunk struct {
	ID             string         `json:"id"`
	DocID          string         `json:"docId"`
	DocName        string         `json:"docName,omitempty"`
	CollectionName string         `json:"collectionName,omitempty"`
	Content        string         `json:"content"`
	Score          float64        `json:"score"`
	RerankScore    float64        `json:"rerankScore,omitempty"`
	SourceChannel  ChannelType    `json:"sourceChannel,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}
