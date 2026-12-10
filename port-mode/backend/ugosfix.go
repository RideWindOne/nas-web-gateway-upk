package main

// UGOS open fixer：容器启动时把 baseAccessInfo.portInfo 补进 UGOS 的应用注册
// config.json，并同步 @appstore 下 .check-upk 的校验清单，让桌面「内嵌打开」
// 知道该连哪个端口。幂等：portInfo 已经正确时什么都不做。
//
// 背景：docker 型 upk 走应用中心安装后，UGOS 只写了 openType: inner，不会自己
// 补 portInfo，桌面因此算不出内嵌窗口要连的地址（表现为点图标打不开）。

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func fixEnabled() bool {
	switch os.Getenv("NWG_UGOS_FIX") {
	case "", "0", "off", "false":
		return false
	}
	return true
}

func readJSONMap(path string) (map[string]interface{}, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func marshalCompact(m map[string]interface{}) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// patchPortInfo 只改 baseAccessInfo.portInfo，返回是否有变化。
func patchPortInfo(path, port string) (bool, error) {
	m, err := readJSONMap(path)
	if err != nil {
		return false, err
	}
	bai, _ := m["baseAccessInfo"].(map[string]interface{})
	if bai == nil {
		bai = map[string]interface{}{}
		m["baseAccessInfo"] = bai
	}
	want := map[string]interface{}{
		"httpsEnable": false,
		"port":        port,
		"httpsPort":   "",
		"urlPath":     "",
	}
	if cur, ok := bai["portInfo"].(map[string]interface{}); ok && samePortInfo(cur, want) {
		return false, nil
	}
	bai["portInfo"] = want
	out, err := marshalCompact(m)
	if err != nil {
		return false, err
	}
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, out) {
		return false, nil
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

func samePortInfo(cur, want map[string]interface{}) bool {
	port, _ := cur["port"].(string)
	if port == "" {
		if n, ok := cur["port"].(float64); ok {
			port = strconv.Itoa(int(n))
		}
	}
	if port != want["port"] {
		return false
	}
	if cur["httpsEnable"] != false {
		return false
	}
	for _, k := range []string{"httpsPort", "urlPath"} {
		if v, ok := cur[k].(string); ok && v != "" {
			return false
		}
	}
	return true
}

// syncCheckUpk 同步 .check-upk 里 config.json 那一行的 hash / size / modify_time，
// 否则安装器认为文件被篡改会回滚。
func syncCheckUpk(storeDir, storeCfg string) error {
	checkPath := filepath.Join(storeDir, ".check-upk")
	b, err := os.ReadFile(checkPath)
	if err != nil {
		return err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	fb, err := os.ReadFile(storeCfg)
	if err != nil {
		return err
	}
	sum := md5.Sum(fb)
	ts := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02T15:04:05+08:00")
	m["config.json"] = map[string]interface{}{
		"hash":        hex.EncodeToString(sum[:]),
		"size":        len(fb),
		"modify_time": ts,
	}
	out, err := marshalCompact(m)
	if err != nil {
		return err
	}
	return os.WriteFile(checkPath, out, 0o644)
}

// applyUGOSFix 是启动时调用的一次性修补，任何失败都只记日志、不影响主服务。
func applyUGOSFix(port int) {
	appID := os.Getenv("NWG_UGOS_APPID")
	if appID == "" {
		appID = "com.ridewind.naswebgateway.inner"
	}
	ugbRoot := os.Getenv("NWG_UGOS_UGB_DIR")
	if ugbRoot == "" {
		ugbRoot = "/host/ugb"
	}
	storeRoot := os.Getenv("NWG_UGOS_STORE_DIR")
	if storeRoot == "" {
		storeRoot = "/host/appstore"
	}

	ugbCfg := filepath.Join(ugbRoot, appID, "config.json")
	storeCfg := filepath.Join(storeRoot, appID, "config.json")
	portStr := strconv.Itoa(port)

	changed := false
	any := false
	for _, p := range []string{ugbCfg, storeCfg} {
		ch, err := patchPortInfo(p, portStr)
		if err != nil {
			log.Printf("ugosfix: patch %s: %v", p, err)
			continue
		}
		any = true
		if ch {
			changed = true
			log.Printf("ugosfix: portInfo -> %s in %s", portStr, p)
		}
	}
	if !any {
		log.Printf("ugosfix: no config.json reachable (%s, %s)", ugbCfg, storeCfg)
		return
	}
	if !changed {
		log.Printf("ugosfix: portInfo already %s, nothing to do", portStr)
		return
	}
	if err := syncCheckUpk(filepath.Join(storeRoot, appID), storeCfg); err != nil {
		log.Printf("ugosfix: sync .check-upk: %v", err)
	} else {
		log.Printf("ugosfix: .check-upk synced")
	}
}
