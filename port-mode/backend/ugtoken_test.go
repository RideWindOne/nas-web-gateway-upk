package main

import "testing"

const sampleCurl = `curl --url 'https://winugnas.cn89.ug.link/ugreen/v1/gateway/proxy/onceToken?proxy_id=17e4bdd3caea4a720640' \
  -H 'Accept: application/json, text/plain, */*' \
  -H 'Client-Id: c19d5ef6-0db8-4515-8617-WEB' \
  -b '_abfpc=414c; token_uid=1000; token=JxEv%2FSuZ4bO' \
  -H 'Referer: https://winugnas.cn89.ug.link/desktop/?os=ugospro' \
  -H 'X-Ugreen-Security-Key: 6f3e3c12b3d4e56cc8d535205cdceb32' \
  -H 'X-Ugreen-Token: 7HFfMhcOMPIAd+v0KVve8Mvq2DlhGqIr2SeCqJVgLLuAugOl0HMTFddkeeUil881bidWOvRAZQcTbDdS7e7yCi+e4EsPDN1WI/ZmZxM44WTUF/tZUE8yAOlgNsU6hAPdmz232LxA0eObG2oQgM1p+lVpILx88W2zhxF17ZBbA0uZTAWbDliP0WbUQaF+8Y5X+V+sz/MZW63PoUrFvqt8/eFWJ4G+A79aTCsn5zccJHZ7311tyFVZlg3P9HYO8h7dyZlb38qQULlYAviNHLDwnhXG7qsF8c7OelX+/nD13yCm/3e2nQByQwlSh0gWOhwYh4FYlGSM2H0hM2yxWPA41A=='`

func TestParseCurl(t *testing.T) {
	c := parseCurlCtx(sampleCurl)
	if c.Cookie == "" || c.UToken == "" || c.SKey == "" {
		t.Fatalf("解析不全: cookie=%d token=%d skey=%q", len(c.Cookie), len(c.UToken), c.SKey)
	}
	if len(c.UToken) < 100 || c.UToken[len(c.UToken)-2:] != "==" {
		t.Fatalf("token 被截断: len=%d tail=%q", len(c.UToken), c.UToken[len(c.UToken)-3:])
	}
	if c.SKey != "6f3e3c12b3d4e56cc8d535205cdceb32" {
		t.Fatalf("安全密钥解析错误: %q", c.SKey)
	}
	if c.ClientID != "c19d5ef6-0db8-4515-8617-WEB" {
		t.Fatalf("Client-Id 解析错误: %q", c.ClientID)
	}
	if c.Host != "winugnas.cn89.ug.link" {
		t.Fatalf("host 解析错误: %q", c.Host)
	}
	t.Logf("cookie=%d token=%d skey=%d client=%s host=%s", len(c.Cookie), len(c.UToken), len(c.SKey), c.ClientID, c.Host)
}
