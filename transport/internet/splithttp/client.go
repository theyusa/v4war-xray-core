package splithttp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apernet/quic-go/http3"
	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/signal/done"
)

// interface to abstract between use of browser dialer, vs net/http
type DialerClient interface {
	IsClosed() bool

	// ctx, url, sessionId, body, uploadOnly
	OpenStream(context.Context, string, string, io.Reader, bool) (io.ReadCloser, net.Addr, net.Addr, error)

	// ctx, url, sessionId, seqStr, body, contentLength
	PostPacket(context.Context, string, string, string, buf.MultiBuffer) error
}

// implements splithttp.DialerClient in terms of direct network connections
type DefaultDialerClient struct {
	transportConfig *Config
	client          *http.Client
	closed          atomic.Bool
	httpVersion     string
	// pool of net.Conn, created using dialUploadConn
	uploadMu       sync.Mutex
	uploadRawPool  []*H1Conn
	retired        atomic.Bool
	dialUploadConn func(ctxInner context.Context) (net.Conn, error)
}

func (c *DefaultDialerClient) IsClosed() bool {
	return c.closed.Load()
}

func (c *DefaultDialerClient) OpenStream(ctx context.Context, url string, sessionId string, body io.Reader, uploadOnly bool) (io.ReadCloser, net.Addr, net.Addr, error) {
	// The caller's timeout covers dialing only. The established stream belongs
	// to the returned reader, even if a retry or redirect reports GotConn again.
	type dialResult struct {
		remote, local net.Addr
		err           error
	}
	ready := make(chan dialResult, 1)
	var once sync.Once
	report := func(r dialResult) { once.Do(func() { ready <- r }) }
	streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	streamCtx = httptrace.WithClientTrace(streamCtx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			report(dialResult{remote: info.Conn.RemoteAddr(), local: info.Conn.LocalAddr()})
		},
	})

	method := "GET" // stream-down
	if body != nil {
		method = c.transportConfig.GetNormalizedUplinkHTTPMethod() // stream-up/one
	}
	req, err := http.NewRequestWithContext(streamCtx, method, url, body)
	if err != nil {
		cancel()
		errors.LogInfoInner(ctx, err, "failed to create HTTP request for "+url)
		return nil, nil, nil, err
	}
	c.transportConfig.FillStreamRequest(req, sessionId, "")

	wrc := &WaitReadCloser{wait: done.New(), cancel: cancel}
	go func() {
		defer func() {
			if c.retired.Load() {
				c.client.CloseIdleConnections()
			}
		}()
		resp, err := c.client.Do(req)
		if err != nil {
			if !uploadOnly { // stream-down is enough
				c.closed.Store(true)
				errors.LogInfoInner(ctx, err, "failed to "+method+" "+url)
			}
			report(dialResult{err: err})
			common.Close(body)
			wrc.Close()
			return
		}
		report(dialResult{}) // Some RoundTrippers omit GotConn.
		if resp.StatusCode != 200 && !uploadOnly {
			errors.LogInfo(ctx, "unexpected status ", resp.StatusCode)
		}
		if resp.StatusCode != 200 || uploadOnly { // stream-up
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close() // if it is called immediately, the upload will be interrupted also
			common.Close(body)
			wrc.Close()
			return
		}
		wrc.Set(resp.Body)
	}()

	select {
	case result := <-ready:
		if result.err != nil {
			wrc.Close()
			return nil, nil, nil, result.err
		}
		return wrc, result.remote, result.local, nil
	case <-ctx.Done():
		wrc.Close()
		return nil, nil, nil, ctx.Err()
	}
}

func (c *DefaultDialerClient) PostPacket(ctx context.Context, url string, sessionId string, seqStr string, payload buf.MultiBuffer) error {
	postCtx, postCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer postCancel()
	method := c.transportConfig.GetNormalizedUplinkHTTPMethod()
	req, err := http.NewRequestWithContext(postCtx, method, url, nil)
	if err != nil {
		return err
	}
	c.transportConfig.FillPacketRequest(req, sessionId, seqStr, payload)

	if c.httpVersion != "1.1" {
		resp, err := c.client.Do(req)
		if err != nil {
			c.closed.Store(true)
			return err
		}

		io.Copy(io.Discard, resp.Body)
		defer resp.Body.Close()

		if resp.StatusCode != 200 {
			return errors.New("bad status code:", resp.Status)
		}
	} else {
		// stringify the entire HTTP/1.1 request so it can be
		// safely retried. if instead req.Write is called multiple
		// times, the body is already drained after the first
		// request
		requestBuff := new(bytes.Buffer)
		requestBuff.Grow(512 + int(req.ContentLength))
		common.Must(req.Write(requestBuff))

		for {
			uploadConn := c.takeUploadConn()
			newConnection := uploadConn == nil
			if newConnection {
				newConn, err := c.dialUploadConn(postCtx)
				if err != nil {
					return err
				}
				uploadConn = NewH1Conn(newConn)
			} else if uploadConn.UnreadedResponsesCount > 0 {
				resp, err := http.ReadResponse(uploadConn.RespBufReader, req)
				if err != nil {
					uploadConn.Close()
					c.closed.Store(true)
					return fmt.Errorf("error while reading response: %s", err.Error())
				}
				_, drainErr := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if drainErr != nil {
					uploadConn.Close()
					return drainErr
				}
				if resp.StatusCode != 200 {
					uploadConn.Close()
					return fmt.Errorf("got non-200 error response code: %d", resp.StatusCode)
				}
				uploadConn.UnreadedResponsesCount--
				if resp.Close {
					uploadConn.Close()
					continue
				}
			}
			_, err := uploadConn.Write(requestBuff.Bytes())
			if err == nil {
				uploadConn.UnreadedResponsesCount++
				c.putUploadConn(uploadConn)
				break
			}
			uploadConn.Close()
			if newConnection {
				return err
			}
		}
	}

	return nil
}

// Explicitly own idle raw upload sockets so the pool can be drained when retired.
func (c *DefaultDialerClient) takeUploadConn() *H1Conn {
	c.uploadMu.Lock()
	defer c.uploadMu.Unlock()
	if len(c.uploadRawPool) == 0 {
		return nil
	}
	i := len(c.uploadRawPool) - 1
	conn := c.uploadRawPool[i]
	c.uploadRawPool[i] = nil
	c.uploadRawPool = c.uploadRawPool[:i]
	return conn
}
func (c *DefaultDialerClient) putUploadConn(conn *H1Conn) {
	c.uploadMu.Lock()
	if !c.retired.Load() && len(c.uploadRawPool) < 32 {
		c.uploadRawPool = append(c.uploadRawPool, conn)
		c.uploadMu.Unlock()
		return
	}
	c.uploadMu.Unlock()
	conn.Close()
}

func (c *DefaultDialerClient) Close() error {
	c.uploadMu.Lock()
	if c.retired.Swap(true) {
		c.uploadMu.Unlock()
		return nil
	}
	c.closed.Store(true)
	pool := c.uploadRawPool
	c.uploadRawPool = nil
	c.uploadMu.Unlock()
	for _, conn := range pool {
		conn.Close()
	}
	if c.client != nil {
		c.client.CloseIdleConnections()
		if h3Transport, ok := c.client.Transport.(*http3.Transport); ok {
			return h3Transport.Close()
		}
	}
	return nil
}

type WaitReadCloser struct {
	cancel context.CancelFunc
	wait   *done.Instance
	reader atomic.Pointer[io.ReadCloser]
}

func (w *WaitReadCloser) Set(rc io.ReadCloser) {
	w.reader.Store(&rc)
	if w.wait.Done() {
		if p := w.reader.Swap(nil); p != nil {
			(*p).Close()
		}
	}
	w.wait.Close()
}

func (w *WaitReadCloser) Read(b []byte) (int, error) {
	rc := w.reader.Load()
	if rc == nil {
		<-w.wait.Wait()
		if rc = w.reader.Load(); rc == nil {
			return 0, io.ErrClosedPipe
		}
	}
	return (*rc).Read(b)
}

func (w *WaitReadCloser) Close() error {
	if w.cancel != nil {
		w.cancel()
	}
	w.wait.Close()
	if p := w.reader.Swap(nil); p != nil {
		return (*p).Close()
	}
	return nil
}
