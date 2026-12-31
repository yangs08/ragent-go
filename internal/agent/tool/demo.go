package tool

import "context"

type demoOrders map[string]Order

// DemoOrders 返回本地演示订单存储（后续接入真实 MCP 工具或业务库后替换）。
func DemoOrders() OrderStore {
	return demoOrders{
		"A100": {ID: "A100", UserID: "alice", Status: "shipped"},
		"A101": {ID: "A101", UserID: "alice", Status: "delivered"},
		"B200": {ID: "B200", UserID: "bob", Status: "pending"},
		"C300": {ID: "C300", UserID: "carol", Status: "delivered"},
	}
}

func (s demoOrders) Find(ctx context.Context, userID, id string) (Order, bool, error) {
	if err := ctx.Err(); err != nil {
		return Order{}, false, err
	}
	value, found := s[id]
	if !found || value.UserID != userID {
		return Order{}, false, nil
	}
	return value, true, nil
}
