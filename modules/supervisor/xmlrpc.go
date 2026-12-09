package supervisor

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// rpcClient talks XML-RPC to supervisord over a unix socket or HTTP. Only
// read-only methods are ever called.
type rpcClient struct {
	url        string // http://host:port/RPC2 (the host is a placeholder for unix sockets)
	user, pass string
	hc         *http.Client
}

// newRPCClient accepts unix:///path/to.sock, http://host:port or host:port.
func newRPCClient(target, user, pass string) *rpcClient {
	c := &rpcClient{user: user, pass: pass}
	tr := &http.Transport{}
	switch {
	case strings.HasPrefix(target, "unix://"):
		sock := strings.TrimPrefix(target, "unix://")
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sock)
		}
		c.url = "http://supervisor/RPC2"
	case strings.Contains(target, "://"):
		c.url = strings.TrimRight(target, "/")
		if !strings.HasSuffix(c.url, "/RPC2") {
			c.url += "/RPC2"
		}
	default:
		c.url = "http://" + strings.TrimRight(target, "/") + "/RPC2"
	}
	c.hc = &http.Client{Timeout: 5 * time.Second, Transport: tr}
	return c
}

func (c *rpcClient) call(ctx context.Context, method string) (any, error) {
	body := `<?xml version="1.0"?><methodCall><methodName>` + method + `</methodName><params></params></methodCall>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml")
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, fmt.Errorf("401 unauthorized; set modules.supervisor.username and password")
	default:
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, c.url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return parseResponse(data)
}

// parseResponse decodes a methodResponse into structs (map[string]any),
// arrays ([]any), int64, float64, bool and string. A fault becomes an error.
func parseResponse(data []byte) (any, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("xml-rpc: bad response: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "fault":
			v, err := readValueIn(d, "fault")
			if err != nil {
				return nil, err
			}
			m, _ := v.(map[string]any)
			return nil, fmt.Errorf("supervisor fault %v: %v", m["faultCode"], m["faultString"])
		case "params":
			return readParams(d)
		}
	}
}

func readParams(d *xml.Decoder) (any, error) {
	var out any
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "value" {
				v, err := readValue(d)
				if err != nil {
					return nil, err
				}
				if out == nil {
					out = v
				}
			}
		case xml.EndElement:
			if t.Name.Local == "params" {
				return out, nil
			}
		}
	}
}

// readValueIn finds the first <value> inside the current element and decodes it.
func readValueIn(d *xml.Decoder, end string) (any, error) {
	var out any
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "value" && out == nil {
				v, err := readValue(d)
				if err != nil {
					return nil, err
				}
				out = v
			}
		case xml.EndElement:
			if t.Name.Local == end {
				return out, nil
			}
		}
	}
}

// readValue decodes the content of a <value> element whose start was just read.
func readValue(d *xml.Decoder) (any, error) {
	var text strings.Builder
	var result any
	typed := false
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.CharData:
			text.Write(t)
		case xml.StartElement:
			typed = true
			switch t.Name.Local {
			case "struct":
				result, err = readStruct(d)
			case "array":
				result, err = readArray(d)
			default:
				var s string
				if err = d.DecodeElement(&s, &t); err == nil {
					result = scalar(t.Name.Local, s)
				}
			}
			if err != nil {
				return nil, err
			}
		case xml.EndElement:
			if t.Name.Local == "value" {
				if !typed {
					return text.String(), nil // untyped values are strings
				}
				return result, nil
			}
		}
	}
}

func scalar(kind, s string) any {
	switch kind {
	case "int", "i4", "i8":
		n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return n
	case "double":
		f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return f
	case "boolean":
		return strings.TrimSpace(s) == "1"
	}
	return s
}

func readStruct(d *xml.Decoder) (map[string]any, error) {
	m := map[string]any{}
	var name string
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "name":
				if err := d.DecodeElement(&name, &t); err != nil {
					return nil, err
				}
			case "value":
				v, err := readValue(d)
				if err != nil {
					return nil, err
				}
				m[name] = v
			}
		case xml.EndElement:
			if t.Name.Local == "struct" {
				return m, nil
			}
		}
	}
}

func readArray(d *xml.Decoder) ([]any, error) {
	var a []any
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "value" {
				v, err := readValue(d)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
		case xml.EndElement:
			if t.Name.Local == "array" {
				return a, nil
			}
		}
	}
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func num(m map[string]any, k string) int64  { n, _ := m[k].(int64); return n }
