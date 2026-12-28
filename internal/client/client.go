package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

func Call(path string, body any, out any) error {
	return call(path, body, out, false)
}

func Fleet(path string, body, out any) error { return call(path, body, out, true) }

func call(path string, body, out any, required bool) error {
	base := os.Getenv("DEVICEPLANE_URL")
	hc := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ca, cert, key := os.Getenv("DP_CA"), os.Getenv("DP_CERT"), os.Getenv("DP_KEY")
	if required || ca != "" || cert != "" || key != "" {
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("fleet requires DEVICEPLANE_URL=https://host:port")
		}
		cfg, err := TLS(ca, cert, key, false)
		if err != nil {
			return err
		}
		hc.Transport = &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}
	}
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	method := "GET"
	var data []byte
	if body != nil {
		method = "POST"
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, base+"/v1/"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: %s", resp.Status, msg)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
