// Immutera Mail 网关：白标邮件系统的控制面入口。
// 只做三件事：托管白标前端、签发自己的会话、把 JMAP 流量转给引擎。
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"gitee.com/l-zhiyuan/immutera-mail/internal/config"
	"gitee.com/l-zhiyuan/immutera-mail/internal/httpapi"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[immutera-mail] ")

	cfg := config.Load()
	webDir := env("IM_WEB_DIR", defaultWebDir())

	apiServer := httpapi.New(cfg, webDir)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      15 * time.Minute,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		log.Printf("start version=%s listen=%s engine=%q web=%s", cfg.Version, cfg.Listen, cfg.EngineURL, webDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	if err := apiServer.Flush(); err != nil {
		log.Printf("flush registry snapshot: %v", err)
	}
}

// defaultWebDir 按可执行文件位置推断 web 目录，兼容 go run 与 systemd 部署。
func defaultWebDir() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Join(filepath.Dir(exe), "..", "web")
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	return "web"
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
