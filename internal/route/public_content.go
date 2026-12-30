package route

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	publicAnnouncement "github.com/perfect-panel/server/internal/handler/public/announcement"
	publicDocument "github.com/perfect-panel/server/internal/handler/public/document"
	publicPortal "github.com/perfect-panel/server/internal/handler/public/portal"
	"github.com/perfect-panel/server/internal/middleware"
	"github.com/perfect-panel/server/internal/svc"
)

func registerPublicAnnouncementRoutes(router *server.Hertz, serverCtx *svc.ServiceContext) {
	group := router.Group("/v1/public/announcement")
	group.Use(middleware.AuthMiddleware(serverCtx), middleware.DeviceMiddleware(serverCtx))
	group.GET("/list", publicAnnouncement.QueryAnnouncementHandler(serverCtx))
}

func registerPublicDocumentRoutes(router *server.Hertz, serverCtx *svc.ServiceContext) {
	group := router.Group("/v1/public/document")
	group.Use(middleware.AuthMiddleware(serverCtx), middleware.DeviceMiddleware(serverCtx))
	group.GET("/detail", publicDocument.QueryDocumentDetailHandler(serverCtx))
	group.GET("/list", publicDocument.QueryDocumentListHandler(serverCtx))
}

func registerPublicPortalRoutes(router *server.Hertz, serverCtx *svc.ServiceContext) {
	portal := router.Group("/v1/public/portal")

	// Existing orders can still use their checkout token without a login session.
	checkout := portal.Group("", middleware.OptionalAuthMiddleware(serverCtx), middleware.DeviceMiddleware(serverCtx))
	checkout.POST("/order/checkout", publicPortal.PurchaseCheckoutHandler(serverCtx))
	checkout.GET("/order/status", publicPortal.QueryPurchaseOrderHandler(serverCtx))
	portal.GET("/order/yifut", publicPortal.YifutRedirectHandler(serverCtx))
	checkout.GET("/payment-method", publicPortal.GetAvailablePaymentMethodsHandler(serverCtx))

	plans := portal.Group("", middleware.AuthMiddleware(serverCtx), middleware.DeviceMiddleware(serverCtx))
	plans.POST("/pre", publicPortal.PrePurchaseOrderHandler(serverCtx))
	plans.POST("/purchase", publicPortal.PurchaseHandler(serverCtx))
	plans.GET("/subscribe", publicPortal.GetSubscriptionHandler(serverCtx))
}
