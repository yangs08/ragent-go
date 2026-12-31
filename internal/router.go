package internal

import (
	"github.com/gin-gonic/gin"

	"ragent-go/internal/bootstrap"
	"ragent-go/internal/controller"
	"ragent-go/internal/middleware"
	"ragent-go/internal/service"
)

// RegisterRoutes binds HTTP endpoints to an already configured Gin engine.
func RegisterRoutes(r *gin.Engine) {
	standard := r.Group("", middleware.RequestTimeout())
	{
		standard.GET("/healthz", controller.Health.Check)
		standard.HEAD("/healthz", controller.Health.Head)
	}
	// Database-disabled development mode exposes health endpoints only.
	if bootstrap.DB == nil {
		return
	}
	{
		standard.POST("/auth/login", middleware.LoginLimit(), controller.Auth.Login)
	}
	protected := standard.Group("", middleware.RequireLogin())
	{
		protected.GET("/user/me", controller.Auth.Me)
		protected.POST("/auth/logout", controller.Auth.Logout)
	}
}

// RegisterAgentRoutes binds authenticated Agent HTTP and SSE routes.
// SSE 聊天路由不挂普通 5s RequestTimeout，由 Agent.Timeout 和单帧写出期限独立约束。
func RegisterAgentRoutes(r *gin.Engine, chat *service.AgentChatService) {
	if bootstrap.DB == nil || chat == nil {
		return
	}
	agentCtrl := controller.NewAgentController(chat)
	standard := r.Group("/agent/v1", middleware.RequestTimeout(), middleware.RequireLogin())
	{
		standard.GET("/meta", agentCtrl.Meta)
		standard.POST("/stop", agentCtrl.Stop)
	}
	// 流式聊天单独挂载 RequireLogin，避免被普通短接口 RequestTimeout 提前中断。
	r.GET("/agent/v1/chat", middleware.RequireLogin(), agentCtrl.Chat)
}
