package main

import (
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/chacha20poly1305"
)

//go:embed web/dist.html
var pageHTML []byte

//go:embed web/anview.apk
var apkFile []byte

const basePort = 47800
const discoveryPort = 47801

var listenPort int

func privateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	v4 := ip.To4() // 100.64/10: Tailscale и подобные частные сети
	return v4 != nil && v4[0] == 100 && v4[1]&0xC0 == 64
}

func startServer() error {
	var ln net.Listener
	var err error
	for i := 0; i < 10; i++ {
		p := basePort + i
		if p == discoveryPort {
			continue
		}
		ln, err = net.Listen("tcp4", fmt.Sprintf(":%d", p))
		if err == nil {
			listenPort = p
			break
		}
	}
	if ln == nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(pageHTML)
	})
	mux.HandleFunc("/AnView.apk", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.android.package-archive")
		w.Header().Set("Content-Disposition", `attachment; filename="AnView.apk"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(apkFile)))
		_, _ = w.Write(apkFile)
	})
	mux.HandleFunc("/ws", handleWS)
	guard := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !privateIP(net.ParseIP(host)) {
			http.Error(w, "local network only", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: guard, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { _ = srv.Serve(ln) }()
	go discovery()
	return nil
}

func discovery() {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: discoveryPort})
	if err != nil {
		return
	}
	buf := make([]byte, 256)
	for {
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if string(buf[:n]) != "ANVIEW?1" || !privateIP(from.IP) {
			continue
		}
		b, _ := json.Marshal(map[string]any{"id": pcID(), "name": hostName(), "port": listenPort})
		_, _ = c.WriteToUDP(b, from)
	}
}

func hostName() string {
	h, _ := os.Hostname()
	if h == "" {
		h = "ПК"
	}
	return h
}

// Адреса ПК: сначала настоящие Wi-Fi/Ethernet, потом виртуальные адаптеры и VPN.
func localIPs() []string {
	if v := os.Getenv("ANVIEW_IP"); v != "" { // задать адрес вручную
		return []string{v}
	}
	type cand struct {
		ip    string
		score int
	}
	var cs []cand
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		n := strings.ToLower(i.Name)
		score := 0
		for _, bad := range []string{"vethernet", "virtual", "vmware", "vbox", "docker", "wsl", "tap", "tun", "vpn", "wireguard", "tailscale", "zerotier", "hamachi", "radmin", "bluetooth", "amnezia", "outline"} {
			if strings.Contains(n, bad) {
				score -= 50
			}
		}
		for _, good := range []string{"wi-fi", "wifi", "wlan", "беспровод", "ethernet", "eth", "подключение по локальной"} {
			if strings.Contains(n, good) {
				score += 10
				break
			}
		}
		if len(i.HardwareAddr) == 0 {
			score -= 20
		}
		as, _ := i.Addrs()
		for _, a := range as {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipn.IP.To4()
			if v4 == nil || !privateIP(v4) || v4.IsLinkLocalUnicast() {
				continue
			}
			s := score
			if v4[0] == 192 && v4[1] == 168 {
				s += 5
			}
			cs = append(cs, cand{v4.String(), s})
		}
	}
	sort.SliceStable(cs, func(a, b int) bool { return cs[a].score > cs[b].score })
	var out []string
	for _, c := range cs {
		out = append(out, c.ip)
	}
	return out
}

// ---- защищённый канал ----

type secureConn struct {
	ws       *websocket.Conn
	tx, rx   cipher.AEAD
	txN, rxN uint64
	wmu      sync.Mutex
}

func deriveKey(sec []byte, label string, cn, sn []byte) []byte {
	m := hmac.New(sha256.New, sec)
	m.Write([]byte(label))
	m.Write(cn)
	m.Write(sn)
	return m.Sum(nil)
}

func nonce(n uint64) []byte {
	b := make([]byte, 12)
	binary.LittleEndian.PutUint64(b[4:], n)
	return b
}

func (s *secureConn) send(p []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ct := s.tx.Seal(make([]byte, 0, len(p)+16), nonce(s.txN), p, nil)
	s.txN++
	_ = s.ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
	return s.ws.WriteMessage(websocket.BinaryMessage, ct)
}

func (s *secureConn) sendJSON(v any) error {
	b, _ := json.Marshal(v)
	return s.send(append([]byte{1}, b...))
}

func (s *secureConn) recv() ([]byte, error) {
	_ = s.ws.SetReadDeadline(time.Now().Add(12 * time.Second))
	mt, b, err := s.ws.ReadMessage()
	if err != nil {
		return nil, err
	}
	if mt != websocket.BinaryMessage {
		return nil, errors.New("bad type")
	}
	p, err := s.rx.Open(nil, nonce(s.rxN), b, nil)
	s.rxN++
	return p, err
}

var upgrader = websocket.Upgrader{
	HandshakeTimeout: 5 * time.Second,
	ReadBufferSize:   4 << 10, WriteBufferSize: 64 << 10,
	// Источник страницы не важен: без ключа канал не открыть.
	CheckOrigin: func(*http.Request) bool { return true },
}

var pendingHandshakes atomic.Int32

func handleWS(w http.ResponseWriter, r *http.Request) {
	if pendingHandshakes.Add(1) > 16 {
		pendingHandshakes.Add(-1)
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			pendingHandshakes.Add(-1)
		}
	}
	defer release()
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)
	_ = ws.SetReadDeadline(time.Now().Add(6 * time.Second))
	_, cn, err := ws.ReadMessage()
	if err != nil || len(cn) != 32 {
		return
	}
	sn := make([]byte, 32)
	if _, err := rand.Read(sn); err != nil {
		return
	}
	if ws.WriteMessage(websocket.BinaryMessage, sn) != nil {
		return
	}
	sec := secret()
	rx, _ := chacha20poly1305.New(deriveKey(sec, "c2s", cn, sn))
	tx, _ := chacha20poly1305.New(deriveKey(sec, "s2c", cn, sn))
	sc := &secureConn{ws: ws, tx: tx, rx: rx}
	hello, err := sc.recv()
	if err != nil {
		time.Sleep(700 * time.Millisecond)
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "code"), time.Now().Add(time.Second))
		return
	}
	var h struct {
		Name    string `json:"name"`
		Quality int    `json:"q"`
	}
	_ = json.Unmarshal(hello, &h)
	release()
	runSession(sc, h.Name, h.Quality)
}

// ---- сеанс ----

type session struct {
	sc      *secureConn
	name    string
	quality atomic.Int32
	monitor atomic.Int32
	acked   atomic.Uint32
	lastIn  atomic.Int64
	ackCh   chan struct{}
	done    chan struct{}
	once    sync.Once
	refresh atomic.Bool
	held    map[uint16]bool
	heldBtn [3]bool
}

func (s *session) stop() { s.once.Do(func() { close(s.done); s.sc.ws.Close() }) }

func (s *session) kick(reason string) {
	_ = s.sc.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4002, reason), time.Now().Add(time.Second))
	time.AfterFunc(200*time.Millisecond, s.stop)
}

var (
	curMu sync.Mutex
	cur   *session
)

func currentSession() *session { curMu.Lock(); defer curMu.Unlock(); return cur }

func runSession(sc *secureConn, name string, q int) {
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	if name == "" {
		name = "Телефон"
	}
	s := &session{sc: sc, name: name, ackCh: make(chan struct{}, 1), done: make(chan struct{}), held: map[uint16]bool{}}
	s.quality.Store(int32(min(max(q, 0), 2)))
	curMu.Lock()
	old := cur
	cur = s
	curMu.Unlock()
	if old != nil {
		old.kick("other")
	}
	notifyState()
	defer func() {
		s.stop()
		s.releaseAll()
		curMu.Lock()
		if cur == s {
			cur = nil
		}
		curMu.Unlock()
		notifyState()
	}()
	mons := monitors()
	names := []string{}
	for i, m := range mons {
		names = append(names, fmt.Sprintf("Экран %d · %d×%d", i+1, m.w(), m.h()))
	}
	if sc.sendJSON(map[string]any{"t": "hello", "name": hostName(), "id": pcID(), "mons": names, "admin": isAdmin()}) != nil {
		return
	}
	go s.videoLoop()
	go s.cursorLoop()
	for {
		p, err := sc.recv()
		if err != nil {
			return
		}
		s.handle(p)
	}
}

type msg struct {
	T string  `json:"t"`
	X float64 `json:"x"`
	Y float64 `json:"y"`
	B int     `json:"b"`
	D int     `json:"d"`
	K uint16  `json:"k"`
	S string  `json:"s"`
	N uint32  `json:"n"`
}

func (s *session) handle(p []byte) {
	var m msg
	if json.Unmarshal(p, &m) != nil {
		return
	}
	if m.T != "ack" && m.T != "p" {
		s.lastIn.Store(time.Now().UnixMilli())
	}
	switch m.T {
	case "ack":
		s.acked.Store(m.N)
		select {
		case s.ackCh <- struct{}{}:
		default:
		}
	case "p":
		_ = s.sc.sendJSON(map[string]any{"t": "p", "n": m.N})
	case "m":
		mouseRel(int32(clamp(m.X, 4000)), int32(clamp(m.Y, 4000)))
	case "a":
		s.mouseAbs(m.X, m.Y)
	case "b":
		if m.B >= 0 && m.B < 3 {
			s.heldBtn[m.B] = m.D == 1
			mouseButton(m.B, m.D == 1)
		}
	case "w":
		mouseWheel(int32(clamp(m.X, 2400)), int32(clamp(m.Y, 2400)))
	case "k":
		if m.K > 0 && m.K < 255 {
			if m.D == 1 {
				s.held[m.K] = true
			} else {
				delete(s.held, m.K)
			}
			keyVK(m.K, m.D == 1)
		}
	case "x":
		typeText(m.S)
	case "q":
		s.quality.Store(int32(min(max(m.B, 0), 2)))
	case "mon":
		s.monitor.Store(int32(m.B))
	case "r":
		s.refresh.Store(true)
	}
}

func clamp(v, lim float64) float64 {
	if v != v {
		return 0
	}
	return max(-lim, min(lim, v))
}

func (s *session) curMon() rect {
	ms := monitors()
	i := int(s.monitor.Load())
	if i < 0 || i >= len(ms) {
		i = 0
	}
	if len(ms) == 0 {
		return rect{0, 0, 1280, 720}
	}
	return ms[i]
}

func (s *session) mouseAbs(x, y float64) {
	m := s.curMon()
	x, y = max(0, min(1, x)), max(0, min(1, y))
	setCursor(m.L+int32(x*float64(m.w()-1)+.5), m.T+int32(y*float64(m.h()-1)+.5))
}

// При обрыве связи ничего не должно остаться зажатым.
func (s *session) releaseAll() {
	for i, d := range s.heldBtn {
		if d {
			mouseButton(i, false)
		}
	}
	for k := range s.held {
		keyVK(k, false)
	}
}

func (s *session) cursorLoop() {
	t := time.NewTicker(16 * time.Millisecond)
	defer t.Stop()
	var last [6]byte
	for n := 0; ; n++ {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		if n%6 != 0 && time.Now().UnixMilli()-s.lastIn.Load() > 1500 {
			continue // без ввода хватает 10 проверок в секунду
		}
		x, y, shape := cursorState()
		m := s.curMon()
		if x < m.L || x >= m.R || y < m.T || y >= m.B {
			shape = 0
		}
		nx := uint16(clamp(float64(x-m.L)/float64(max(1, m.w()-1)), 1) * 65535 * b2f(x >= m.L))
		ny := uint16(clamp(float64(y-m.T)/float64(max(1, m.h()-1)), 1) * 65535 * b2f(y >= m.T))
		b := [6]byte{3, byte(nx), byte(nx >> 8), byte(ny), byte(ny >> 8), shape}
		if b != last {
			last = b
			if s.sc.send(b[:]) != nil {
				s.stop()
				return
			}
		}
	}
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
