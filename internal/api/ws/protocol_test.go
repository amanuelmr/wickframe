// SPDX-License-Identifier: AGPL-3.0-only

package ws

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
)

func subscribeMsg(sub, tf string) string {
	return fmt.Sprintf(`{"type":"subscribe","sub":%q,"channel":"candles","instrument":"fake:DEMO","tf":%q}`, sub, tf)
}

// roundTrip sends an application ping and waits for its pong, so every
// message sent before it has been handled.
func roundTrip(t *testing.T, c *websocket.Conn) {
	t.Helper()
	write(t, c, `{"type":"ping","id":"sync"}`)
	expect(t, c, `{"type":"pong","id":"sync"}`)
}

func TestUnsubscribeReleasesTheSeriesAtOnce(t *testing.T) {
	_, url, _ := start(t)
	c := dial(t, url, Protocol)
	write(t, c, subscribeMsg("a", "5m"))
	expect(t, c, `{"type":"subscribed","sub":"a","seq":0,"lastClosedT":120000}`)
	write(t, c, subscribeMsg("b", "5m"))
	expect(t, c, `{"type":"subscribed","sub":"b","seq":0,"lastClosedT":120000}`)

	write(t, c, `{"type":"unsubscribe","sub":"a"}`)
	roundTrip(t, c)
	if n := users.demo5m(); n != 1 {
		t.Errorf("fake:DEMO 5m has %d users after one of two unsubscribed, want 1", n)
	}
	write(t, c, `{"type":"unsubscribe","sub":"a"}`)
	expect(t, c, `{"type":"error","sub":"a","code":"invalid_message","message":"no subscription a"}`)
	write(t, c, `{"type":"unsubscribe","sub":"b"}`)
	roundTrip(t, c)
	if n := users.demo5m(); n != 0 {
		t.Errorf("fake:DEMO 5m has %d users after both unsubscribed, want 0", n)
	}
	// The id is free again.
	write(t, c, subscribeMsg("a", "5m"))
	expect(t, c, `{"type":"subscribed","sub":"a","seq":0,"lastClosedT":120000}`)
}

func TestADuplicateSubscriptionIDIsAnError(t *testing.T) {
	_, url, _ := start(t)
	c := dial(t, url, Protocol)
	write(t, c, subscribeMsg("a", "1m"))
	expect(t, c, `{"type":"subscribed","sub":"a","seq":0,"lastClosedT":120000}`)
	write(t, c, subscribeMsg("a", "5m"))
	expect(t, c, `{"type":"error","sub":"a","code":"invalid_message","message":"subscription a already exists"}`)
}

func TestAConnectionHoldsAtMost200Subscriptions(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	url, _ := serveGateway(t, config(clk))
	c := dial(t, url, Protocol)
	for i := range maxSubscriptions {
		if i%subscribeRate == 0 {
			clk.Advance(time.Second) // stay within the message rate
		}
		sub := fmt.Sprintf("s%d", i)
		write(t, c, subscribeMsg(sub, "1m"))
		expect(t, c, fmt.Sprintf(`{"type":"subscribed","sub":%q,"seq":0,"lastClosedT":120000}`, sub))
	}
	clk.Advance(time.Second)
	write(t, c, subscribeMsg("one-more", "1m"))
	expect(t, c, `{"type":"error","sub":"one-more","code":"rate_limited","message":"at most 200 subscriptions per connection"}`)
	write(t, c, `{"type":"unsubscribe","sub":"s0"}`)
	write(t, c, subscribeMsg("one-more", "1m"))
	expect(t, c, `{"type":"subscribed","sub":"one-more","seq":0,"lastClosedT":120000}`)
}

func TestSubscribeAndUnsubscribeMessagesAreLimitedTo20ASecond(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	url, _ := serveGateway(t, config(clk))
	c := dial(t, url, Protocol)
	limited := `{"type":"error","sub":"x","code":"rate_limited","message":"at most 20 subscribe or unsubscribe messages a second"}`
	notFound := `{"type":"error","sub":"x","code":"invalid_message","message":"no subscription x"}`

	for range subscribeRate {
		write(t, c, `{"type":"unsubscribe","sub":"x"}`)
		expect(t, c, notFound)
	}
	write(t, c, `{"type":"unsubscribe","sub":"x"}`)
	expect(t, c, limited)
	roundTrip(t, c) // pings are not limited

	clk.Advance(time.Second / subscribeRate) // one token back
	write(t, c, `{"type":"unsubscribe","sub":"x"}`)
	expect(t, c, notFound)
	write(t, c, `{"type":"unsubscribe","sub":"x"}`)
	expect(t, c, limited)
}

func TestTheOriginMustBeAllowed(t *testing.T) {
	_, url, _ := start(t)
	for _, tt := range []struct {
		origin string
		ok     bool
	}{
		{allowedOrigin, true},
		{"HTTP://Charts.Example.TEST:80", true}, // the same origin, written differently
		{"", true},                              // not a browser page
		{"http://evil.example.test", false},
		{"http://charts.example.test:8080", false},
		{"https://charts.example.test", false},
		{"null", false},
	} {
		header := http.Header{}
		if tt.origin != "" {
			header.Set("Origin", tt.origin)
		}
		c, res, err := websocket.Dial(t.Context(), url, &websocket.DialOptions{Subprotocols: []string{Protocol}, HTTPHeader: header})
		if tt.ok {
			if err != nil {
				t.Errorf("origin %q: %v, want a connection", tt.origin, err)
				continue
			}
			_ = c.CloseNow()
			continue
		}
		if err == nil {
			_ = c.CloseNow()
			t.Errorf("origin %q connected, want 403", tt.origin)
			continue
		}
		if res == nil || res.StatusCode != http.StatusForbidden {
			t.Errorf("origin %q: %v, want 403", tt.origin, err)
		}
		if res != nil {
			_ = res.Body.Close()
		}
	}
}

// pipeListener serves connections made with dial over net.Pipe, so a server
// runs inside a synctest bubble.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	close(l.done)
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	server, client := net.Pipe()
	l.conns <- newBufferedConn(server)
	return client, nil
}

// bufferedConn queues writes like a socket's send buffer, so a server write
// does not wait for the peer to read, which net.Pipe alone would make it do.
type bufferedConn struct {
	net.Conn
	mu     sync.Mutex
	queue  [][]byte
	ready  chan struct{}
	closed chan struct{}
}

func newBufferedConn(c net.Conn) *bufferedConn {
	b := &bufferedConn{Conn: c, ready: make(chan struct{}, 1), closed: make(chan struct{})}
	go b.flush()
	return b
}

func (b *bufferedConn) Write(p []byte) (int, error) {
	select {
	case <-b.closed:
		return 0, net.ErrClosed
	default:
	}
	b.mu.Lock()
	b.queue = append(b.queue, slices.Clone(p))
	b.mu.Unlock()
	select {
	case b.ready <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (b *bufferedConn) flush() {
	for {
		select {
		case <-b.closed:
			return
		case <-b.ready:
		}
		b.mu.Lock()
		queue := b.queue
		b.queue = nil
		b.mu.Unlock()
		for _, p := range queue {
			if _, err := b.Conn.Write(p); err != nil {
				return
			}
		}
	}
}

func (b *bufferedConn) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return b.Conn.Close()
}

func TestKeepaliveDropsAClientThatStopsAnsweringPings(t *testing.T) {
	for _, answering := range []bool{false, true} {
		t.Run(fmt.Sprintf("answering=%v", answering), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(config(clock.System{}))
				l := newPipeListener()
				srv := &http.Server{Handler: g, ReadHeaderTimeout: time.Second}
				go func() { _ = srv.Serve(l) }()
				defer func() { _ = srv.Close() }()

				client := &http.Client{Transport: &http.Transport{DialContext: l.dial}}
				c, _, err := websocket.Dial(t.Context(), "ws://pipe/api/v1/ws", &websocket.DialOptions{ //nolint:bodyclose // closed by the library on success
					Subprotocols: []string{Protocol}, HTTPClient: client,
				})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.CloseNow() }()
				if answering {
					// A reader answers pings, as browsers do.
					go func() {
						for {
							if _, _, err := c.Read(context.Background()); err != nil {
								return
							}
						}
					}()
				}
				ended := make(chan struct{})
				go func() {
					g.Wait()
					close(ended)
				}()

				// 05-realtime §2.1: a ping every 20 s, and no pong within
				// 40 s ends the connection, so it ends at 60 s.
				time.Sleep(59 * time.Second)
				synctest.Wait()
				select {
				case <-ended:
					t.Fatal("the connection ended before the pong timeout")
				default:
				}
				time.Sleep(2 * time.Second)
				synctest.Wait()
				select {
				case <-ended:
					if answering {
						t.Fatal("a client answering pings was dropped")
					}
				default:
					if !answering {
						t.Fatal("a client that stopped answering pings is still connected")
					}
				}
				if answering {
					time.Sleep(10 * time.Minute)
					synctest.Wait()
					select {
					case <-ended:
						t.Fatal("a client answering pings was dropped")
					default:
					}
				}
			})
		})
	}
}
