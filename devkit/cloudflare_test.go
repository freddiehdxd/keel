package devkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCloudflareRangesBecomeAnNginxFile(t *testing.T) {
	lists := map[string]string{"/v4": "173.245.48.0/20\n103.21.244.0/22\n", "/v6": "2400:cb00::/32\n\n"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(lists[r.URL.Path])) }))
	defer srv.Close()
	ranges, err := fetchCloudflareRanges(context.Background(), srv.Client(), []string{srv.URL + "/v4", srv.URL + "/v6"})
	if err != nil || len(ranges) != 3 {
		t.Fatalf("ranges = %v, %v", ranges, err)
	}
	conf := cloudflareRealIPConf(ranges, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
	for _, want := range []string{"set_real_ip_from 173.245.48.0/20;", "set_real_ip_from 2400:cb00::/32;", "real_ip_header CF-Connecting-IP;", "Fetched 2027-01-02"} {
		if !strings.Contains(conf, want) {
			t.Errorf("the file lacks %q:\n%s", want, conf)
		}
	}
}

func TestABadListIsRefusedWhole(t *testing.T) {
	for name, body := range map[string]string{
		"not a range":    "173.245.48.0/20\n<html>error</html>\n",
		"everything":     "0.0.0.0/0\n",
		"too wide":       "10.0.0.0/7\n",
		"empty":          "\n\n",
		"a bare address": "173.245.48.1\n",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		if ranges, err := fetchCloudflareRanges(context.Background(), srv.Client(), []string{srv.URL}); err == nil {
			t.Errorf("%s: accepted as %v", name, ranges)
		}
		srv.Close()
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer down.Close()
	if _, err := fetchCloudflareRanges(context.Background(), down.Client(), []string{down.URL}); err == nil {
		t.Error("an error answer was accepted")
	}
}
