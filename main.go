// Command deepgo runs a local coding-agent harness with a web UI.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"deepgo/internal/app"
	"deepgo/internal/llm"
	"deepgo/internal/server"
	"deepgo/internal/term"
)

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	port := flag.Int("port", 3080, "port on 127.0.0.1")
	dir := flag.String("data", envOr("DEEPGO_HOME", filepath.Join(home, ".deepgo")), "private state directory")
	workspace := flag.String("workspace", "", "workspace to open (default: the current directory on first run)")
	model := flag.String("model", "deepseek-flash", "default model")
	steps := flag.Int("max-steps", 100, "model calls allowed in one turn")
	window := flag.Int("context-window", 1<<20, "model context size in tokens; long chats are summarised at 80%")
	noOpen := flag.Bool("no-open", false, "serve only: open no window or browser")
	inBrowser := flag.Bool("browser", false, "use the web browser instead of the app window")
	flag.Parse()

	abs, err := filepath.Abs(*dir)
	if err != nil {
		log.Fatal(err)
	}
	setupOutput(abs)
	a, err := app.New(app.Config{Dir: abs, UserHome: home, DefaultModel: *model, MaxSteps: *steps, ContextWindow: *window,
		Open:   openPath,
		APIKey: os.Getenv("DEEPSEEK_API_KEY"), BaseURL: envOr("DEEPSEEK_BASE_URL", llm.DefaultBaseURL)})
	if err != nil {
		log.Fatal(err)
	}
	ws := *workspace
	if ws == "" {
		if ws, err = os.Getwd(); err != nil {
			log.Fatal(err)
		}
	}
	if ws, err = filepath.Abs(ws); err != nil {
		log.Fatal(err)
	}
	if err := a.EnsureWorkspace(ws, *workspace != ""); err != nil {
		log.Fatal(err)
	}

	token, err := loadToken(filepath.Join(abs, "token"))
	if err != nil {
		log.Fatal(err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		alert("Cannot start on " + addr + ". DeepGo may already be running.\n\n" + err.Error())
		log.Fatal(err)
	}
	addr = ln.Addr().String()
	url := "http://" + addr + "/?token=" + token
	fmt.Println("deepgo is listening on", url)
	terminals := term.New()
	srv := &http.Server{Handler: &server.Server{App: a, Token: token, Addr: addr, Terminals: terminals}, ReadHeaderTimeout: 10 * time.Second}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		<-stop.Done()
		srv.Close()
	}()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	// The window lives on the main thread; closing it ends the program.
	switch {
	case *noOpen:
		err = <-served
	case *inBrowser || !runWindow(url, abs):
		openBrowser(url)
		err = <-served
	default:
		srv.Close()
		err = <-served
	}
	if !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
	}
	terminals.Shutdown()
	a.Close() // background jobs run in their own process groups
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func loadToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil && len(strings.TrimSpace(string(data))) >= 32 {
		return strings.TrimSpace(string(data)), nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var b [24]byte
	rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	return token, os.WriteFile(path, []byte(token+"\n"), 0o600)
}

func openBrowser(url string) {
	if err := openPath(url); err != nil {
		log.Printf("open the URL above in a browser (%v)", err)
	}
}

// openPath hands a URL or file to the system's default program.
func openPath(url string) error {
	name, args := "xdg-open", []string{url}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	return exec.Command(name, args...).Start()
}
