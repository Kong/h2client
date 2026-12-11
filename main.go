package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func makeH2Request(
	method string, url string,
	headerMap map[string]string, requestBody io.Reader,
	client *http.Client, stremMode bool) error {

	var reqBody *bytes.Buffer

	if requestBody == nil || stremMode {
		reqBody = new(bytes.Buffer)
	} else {
		// convert the buffer to a interface that supports `.Len()` so that Content-Length header is added
		b, err := io.ReadAll(requestBody)
		if err != nil {
			return err
		}
		reqBody = bytes.NewBuffer(b)
	}

	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		return err
	}

	// Add headers to request
	for key, value := range headerMap {
		if strings.ToLower(key) == "method" {
			req.Method = value
		} else if strings.ToLower(key) == "authority" {
			req.Host = value
		} else if strings.ToLower(key) == "path" {
			req.URL.Path = value
		} else {
			req.Header.Set(key, value)
		}
	}

	// Make request
	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	// Create map to hold headers and body
	m := make(map[string]interface{})

	// Add headers to nested map
	headers := make(map[string]interface{})
	for k, v := range resp.Header {
		if len(v) == 1 {
			headers[k] = v[0]
		} else {
			headers[k] = v
		}
	}
	headers["status"] = fmt.Sprintf("%d", resp.StatusCode)
	m["headers"] = headers

	// Add body to map
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	m["body"] = string(responseBody)

	// Encode as JSON and print
	jsonResponse, err := json.Marshal(m)
	if err != nil {
		return err
	}
	fmt.Println(string(jsonResponse))

	return nil
}

func newClient(http1, skipVerify bool, timeout time.Duration) *http.Client {
	tlsConfig := &tls.Config{InsecureSkipVerify: skipVerify}
	var protocols http.Protocols
	client := &http.Client{Timeout: timeout}
	if http1 {
		protocols.SetHTTP1(true)
	} else {
		protocols.SetHTTP2(true)
		protocols.SetUnencryptedHTTP2(true)
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != via[0].URL.Scheme {
				return fmt.Errorf("HTTP/2 redirect changed scheme from %s to %s", via[0].URL.Scheme, req.URL.Scheme)
			}
			// Keep net/http's default redirect limit when installing this policy.
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return nil
		}
		// A TLS server can omit ALPN. Reject it before Transport sends an HTTP/1.1 request.
		tlsConfig.VerifyConnection = func(state tls.ConnectionState) error {
			if state.NegotiatedProtocol != "h2" {
				return fmt.Errorf("expected ALPN protocol h2, negotiated %q", state.NegotiatedProtocol)
			}
			return nil
		}
	}

	client.Transport = &http.Transport{
		TLSClientConfig: tlsConfig,
		Protocols:       &protocols,
	}
	return client
}

func main() {
	// Note: try set GODEBUG=http2debug=1 if you are debugging this go program
	url := flag.String("url", "", "URL to make request to")
	skipVerify := flag.Bool("skip-verify", false, "Skip TLS verification")
	timeout := flag.Int("timeout", 5, "Timeout in seconds")
	headersFlag := flag.String("headers", "", "Headers to set, comma separated")
	http1Flag := flag.Bool("http1", false, "Use HTTP/1.[01] protocol")
	postFlag := flag.Bool("post", false, "Use POST, body is read from standard input")
	streamMode := flag.Bool("stream", false, "Use stream mode in HTTP2 transport, which means the request has no 'Content-Length' header")
	flag.Parse()

	// Create headers map
	headerMap := make(map[string]string)
	if *headersFlag != "" {
		headersList := strings.Split(*headersFlag, ",")
		for _, header := range headersList {
			splitHeader := strings.Split(header, "=")
			key := strings.TrimPrefix(splitHeader[0], ":")
			headerMap[key] = splitHeader[1]
		}
	}

	client := newClient(*http1Flag, *skipVerify, time.Duration(*timeout)*time.Second)

	var method string
	var body io.Reader
	if *postFlag {
		method = "POST"
		body = os.Stdin
	} else {
		method = "GET"
	}

	// Make request
	err := makeH2Request(method, *url, headerMap, body, client, *streamMode)
	if err != nil {
		panic(err)
	}
}
