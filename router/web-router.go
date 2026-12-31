package router

import (
	"embed"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	IndexPage []byte
}

func SetWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher gin.HandlerFunc) {
	frontendFS := common.EmbedFolder(assets.BuildFS, "web/classic/dist")

	// Uploaded branding assets are served from the persistent data volume. This
	// must be a real route: the NoRoute fallback below serves the embedded
	// frontend for any unmatched path and would otherwise swallow these requests.
	router.GET("/uploads/branding/*filepath", func(c *gin.Context) {
		name := filepath.Base(c.Param("filepath"))
		if name == "" || name == "." || name == ".." {
			c.Status(http.StatusNotFound)
			return
		}
		// File names are random, so a replaced asset never reuses a path.
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		// Uploaded SVG is served as an image only: nosniff plus an explicit
		// Content-Type keeps a script-bearing SVG from executing on this origin.
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		c.File(filepath.Join(service.BrandingUploadDir, name))
	})

	router.NoRoute(
		pluginDispatcher,
		middleware.RouteTag("web"),
		gzip.Gzip(gzip.DefaultCompression),
		middleware.AccessTokenAudit(),
		middleware.GlobalWebRateLimit(),
		middleware.Cache(),
		static.Serve("/", frontendFS),
		func(c *gin.Context) {
			if strings.HasPrefix(c.Request.RequestURI, "/v1") || strings.HasPrefix(c.Request.RequestURI, "/api") || strings.HasPrefix(c.Request.RequestURI, "/assets") {
				controller.RelayNotFound(c)
				return
			}
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", assets.IndexPage)
		},
	)
}
