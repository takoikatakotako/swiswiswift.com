package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	listenAddr = "127.0.0.1:8080"
	ttsURL     = "http://127.0.0.1:18080/v1/audio/speech"
	maxChars   = 300
)

//go:embed index.html
var indexHTML []byte

var (
	client = &http.Client{Timeout: 60 * time.Second}
	slots  = make(chan struct{}, 2) // 同時に合成するのは2件まで
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("POST /api/speech", speech)

	server := &http.Server{
		Addr:              listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("listening on %s", listenAddr)
	log.Fatal(server.ListenAndServe())
}

func speech(w http.ResponseWriter, r *http.Request) {
	// JSONだけを受け付け、ほかのサイトのフォームからの送信を防ぐ
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "JSONで送ってください", http.StatusUnsupportedMediaType)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		http.Error(w, "JSONを読み取れません", http.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(in.Text)
	if n := utf8.RuneCountInString(text); n == 0 || n > maxChars {
		http.Error(w, "文章は1〜300文字にしてください", http.StatusBadRequest)
		return
	}

	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		http.Error(w, "混み合っています", http.StatusServiceUnavailable)
		return
	}

	body, err := json.Marshal(map[string]string{
		"input":           text,
		"voice":           "genki",
		"codec_decoder":   "w768-48k",
		"response_format": "mp3",
	})
	if err != nil {
		http.Error(w, "リクエストを作れません", http.StatusInternalServerError)
		return
	}
	// r.Context()を渡すと、ブラウザが切断したときに合成も止まる
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, ttsURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "リクエストを作れません", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := client.Do(req)
	if err != nil {
		log.Printf("tts: %v", err)
		http.Error(w, "音声合成サーバーに接続できません", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		log.Printf("tts: HTTP %d", res.StatusCode)
		http.Error(w, "音声を作れませんでした", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	if _, err := io.Copy(w, res.Body); err != nil {
		log.Printf("copy: %v", err)
	}
}
