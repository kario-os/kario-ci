package adscan

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/jsrt/nativetest"
)

// The list parses, names the SDKs the rule names (33-app-guidelines.md
// §4) and its sources' licences, and a broken one is refused.
func TestList(t *testing.T) {
	l, err := Parse(listJSON)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pangle", "GDT", "Baidu Union", "Kuaishou Union", "Alimama", "AdMob", "DoubleClick", "Unity Ads", "AppLovin", "ironSource", "Umeng", "Google Analytics"} {
		if !slices.ContainsFunc(l.Entries, func(e Entry) bool { return strings.Contains(e.Name, want) }) {
			t.Errorf("no entry for %s", want)
		}
	}
	if !slices.ContainsFunc(l.Sources, func(s Source) bool { return s.Licence == "MIT" && strings.HasPrefix(s.URL, "https://") }) {
		t.Error("no source to refresh the list from")
	}
	for _, c := range []struct {
		edit func(*List)
		want string
	}{
		{func(l *List) { l.Entries[0].Kind = "spam" }, `kind "spam"`},
		{func(l *List) { l.Entries[1].Domains = append(l.Entries[1].Domains, l.Entries[0].Domains[0]) }, "domain pangolin-sdk-toutiao.com in"},
		{func(l *List) { l.Entries[0].Domains = append(l.Entries[0].Domains, "cdn.pangle.io") }, "cdn.pangle.io is covered by pangle.io"},
		{func(l *List) { l.Entries[0].Domains = []string{"Pangle.io"} }, "not a lowercase domain"},
		{func(l *List) { l.Entries[0].Markers = []string{"Ad"} }, "at least 5"},
		{func(l *List) { l.Entries[0].Ref = "" }, "no ref"},
		{func(l *List) { l.Entries[2].Name = l.Entries[1].Name }, "twice"},
		{func(l *List) { l.Entries[0].Domains, l.Entries[0].Markers = nil, nil }, "no domains or markers"},
		{func(l *List) { l.Sources[0].Licence = "" }, "a licence"},
		{func(l *List) { l.Browser = append(l.Browser, Rule{}) }, "browser rule"},
		{func(l *List) {
			l.Entries[0].Checked = []Release{{SDK: "x 1.0", URL: "http://x.example/x.aar", Date: "2026-12-14", Matched: []string{"pangle.io"}}}
		}, "its https URL"},
		{func(l *List) {
			l.Entries[0].Checked = []Release{{SDK: "x 1.0", URL: "https://x.example/x.aar", Date: "14.12.2026", Matched: []string{"pangle.io"}}}
		}, "the date"},
		{func(l *List) {
			l.Entries[0].Checked = []Release{{SDK: "x 1.0", URL: "https://x.example/x.aar", Date: "2026-12-14"}}
		}, "what matched"},
		{func(l *List) {
			l.Entries[0].Checked = []Release{{SDK: "x 1.0", URL: "https://x.example/x.aar", Date: "2026-12-14", Matched: []string{"com.applovin"}}}
		}, `x 1.0 matched "com.applovin", which the entry does not have`},
		{func(l *List) { l.Browser[0].Trigger.ResourceType = []string{"top-document"} }, `resource-type "top-document"`},
		{func(l *List) { l.Browser[0].Trigger.LoadContext = []string{"top"} }, `load-context "top"`},
		{func(l *List) { l.BrowserTestDomains = []string{"umeng.com"} }, "under .localhost"},
	} {
		bad, _ := Parse(listJSON)
		c.edit(bad)
		raw, _ := json.Marshal(bad)
		if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
	if _, err := Parse([]byte(`{"about": "x", "licence": "x", "sources": [{"name": "x", "licence": "x", "use": "x"}], "extra": 1}`)); err == nil {
		t.Error("a field the list does not have passed")
	}
	for _, want := range []string{"Pangle", "GDT", "Baidu Union", "Kuaishou Union", "Alimama", "Sigmob", "Mintegral", "AdMob", "Unity Ads", "AppLovin",
		"ironSource", "Meta Audience Network", "Vungle", "Chartboost", "InMobi", "Ad measurement", "Firebase Analytics", "Baidu Tongji", "Umeng",
		"AppsFlyer", "Adjust", "TikTok", "Getui", "JPush", "GrowingIO", "Sensors Data", "Branch"} {
		if !slices.ContainsFunc(l.Entries, func(e Entry) bool { return strings.Contains(e.Name, want) && len(e.Checked) > 0 }) {
			t.Errorf("%s was not checked against a release of its SDK", want)
		}
	}
}

// ListVersion is a SHA-256, the same at every call, of the list and the
// scan's revision, not of the list alone.
func TestListVersion(t *testing.T) {
	v := ListVersion()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(v) || ListVersion() != v {
		t.Fatalf("ListVersion %q", v)
	}
	if bare := sha256.Sum256(listJSON); v == hex.EncodeToString(bare[:]) {
		t.Error("ListVersion is the list's alone, without the scan's revision")
	}
}

// What the list took from the SDKs' releases (each entry's "checked") and
// the SDKs the owner counted in on 2026-12-14 (push: Getui, JPush;
// analytics and attribution: GrowingIO, Sensors Data, Branch, Tencent
// Beacon and MTA) are found as those SDKs carry them: Java classes in
// their slashed form, Objective-C classes, the servers in their URLs; and
// what only looks like them is not.
func TestSDKSamples(t *testing.T) {
	for _, c := range []struct {
		sample, entry string
		want          []string
	}{
		{"Lcom/bykv/vk/openvk/TTVfNative;", "Pangle", []string{"com.bykv.vk"}},
		{"Lcom/bytedance/sdk/pangle/a;\x00Lcom/pgl/ssdk/ces/b;", "Pangle", []string{"com.bytedance.sdk.pangle", "com.pgl.ssdk"}},
		{"https://sf16-static.i18n-pglstatp.com/obj/a.js https://api16-access-ttp.tiktokpangle.us/api/ad/union/sdk/get_ads/", "Pangle", []string{"i18n-pglstatp.com", "tiktokpangle.us"}},
		{"api16-access-ttp-b.tiktokpangle-b.us lf-static.tiktokpangle-cdn-us.com", "Pangle", []string{"tiktokpangle-b.us", "tiktokpangle-cdn-us.com"}},
		{"https://www.csjplatform.com/privacy https://apps.oceanengine.com/customer/api/app/pkg_info", "Pangle", []string{"csjplatform.com", "oceanengine.com"}},
		{"https://pgdt.ugdtimg.com/gdt/0/a.jpg", "GDT", []string{"ugdtimg.com"}},
		{"Lcom/baidu/mobad/feeds/BaiduNative;", "Baidu Union", []string{"com.baidu.mobad"}},
		{"https://mobads-pre-config.cdn.bcebos.com/a https://mobads-pre-config.bj.bcebos.com/b", "Baidu Union", []string{"mobads-pre-config.cdn.bcebos.com", "mobads-pre-config.bj.bcebos.com"}},
		{"https://www.mintegral.net/ _OBJC_CLASS_$_MTGSDK", "Mintegral", []string{"mintegral.net", "MTGSDK"}},
		{"Lcom/google/android/libraries/ads/mobile/sdk/MobileAds;\x00Lcom/google/ads/mediation/MediationAdapter;", "AdMob", []string{"com.google.android.libraries.ads.mobile.sdk", "com.google.ads.mediation"}},
		{"https://p.applov.in/a https://u.appl.vn/b https://support.axon.ai/en/max", "AppLovin", []string{"applov.in", "appl.vn", "axon.ai"}},
		{"https://o-sdk.mediation.unity3d.com/ https://cdn.iads.unity3d.com/ https://akm.ssacdn.com/", "ironSource", []string{"mediation.unity3d.com", "iads.unity3d.com", "ssacdn.com"}},
		{"https://secure.ironbeast.io/ https://postlog.supersonic.com/ http://ironsource.mobi/", "ironSource", []string{"ironbeast.io", "postlog.supersonic.com", "ironsource.mobi"}},
		{"Lcom/unity3d/mediation/LevelPlay;\x00Lcom/unity3d/ironsourceads/IronSourceAds;\x00LevelPlayAdInfo", "ironSource", []string{"com.unity3d.mediation", "com.unity3d.ironsourceads", "LevelPlayAdInfo"}},
		{"https://an.facebook.com/placementbid.ortb", "Meta Audience Network", []string{"an.facebook.com"}},
		{"_OBJC_CLASS_$_ChartboostSDK", "Chartboost", []string{"ChartboostSDK"}},
		{"https://supply.inmobicdn.net/sdkconfig InMobiSDK.framework", "InMobi", []string{"inmobicdn.net", "InMobiSDK"}},
		{"Lcom/iab/omid/library/applovin/Omid;", "Ad measurement", []string{"com.iab.omid.library"}},
		{"https://app-analytics-services.com/a https://app-analytics-services-att.com/a GoogleAppMeasurement", "Firebase Analytics", []string{"app-analytics-services.com", "app-analytics-services-att.com", "GoogleAppMeasurement"}},
		{"var host = 'https://umini.shujupie.com';", "Umeng", []string{"shujupie.com"}},
		{"https://impressions.onelink.me/a", "AppsFlyer", []string{"onelink.me"}},
		{"https://consent.adjust.cn/a consent.adjust.net.in _OBJC_CLASS_$_ADJConfig", "Adjust", []string{"adjust.cn", "adjust.net.in", "ADJConfig"}},
		{"Lcom/tiktok/appevents/TTAppEventLogger;\x00https://analytics.us.tiktok.com/api/v2/pixel", "TikTok", []string{"com.tiktok.appevents", "analytics.us.tiktok.com"}},
		{"TanxSDK.framework", "Tanx", []string{"TanxSDK"}},
		{"Lcom/igexin/sdk/PushManager;\x00Lcom/getui/gtc/GtcManager;\x00_OBJC_CLASS_$_GeTuiSdk", "Getui", []string{"com.igexin", "com.getui", "GeTuiSdk"}},
		{"https://sdk-open-phone.getui.com/api.php c-hzgt3.getui.net b-gtc.gepush.com sdk.open.phone.igexin.com", "Getui", []string{"getui.com", "getui.net", "gepush.com", "igexin.com"}},
		{"Lcn/jpush/android/api/JPushInterface;\x00Lcn/jiguang/api/JCoreManager;\x00_OBJC_CLASS_$_JPUSHService", "JPush", []string{"cn.jpush.android", "cn.jiguang", "JPUSHService"}},
		{"https://www.jiguang.cn/license tsis.jpush.cn", "JPush", []string{"jiguang.cn", "jpush.cn"}},
		{"Lcom/growingio/android/sdk/autotrack/GrowingAutotracker;\x00GrowingTracker GrowingAnalytics", "GrowingIO", []string{"com.growingio", "GrowingAutotracker", "GrowingTracker", "GrowingAnalytics"}},
		{"https://napi.growingio.com/v3 release-messages.growingio.cn https://assets.giocdn.com/2.1/gio.js", "GrowingIO", []string{"growingio.com", "growingio.cn", "giocdn.com"}},
		{"Lcom/sensorsdata/analytics/android/sdk/SensorsDataAPI;\x00SensorsAnalyticsSDK", "Sensors Data", []string{"com.sensorsdata.analytics", "SensorsAnalyticsSDK"}},
		{"document.cookie = 'sensorsdata2015jssdkcross=' + id; post('https://sdk-test.cloud.sensorsdata.cn:8106/sa')", "Sensors Data", []string{"sensorsdata2015", "sensorsdata.cn"}},
		{"Lio/branch/referral/Branch;\x00BranchUniversalObject BranchSDK", "Branch", []string{"io.branch", "BranchUniversalObject", "BranchSDK"}},
		{"https://api2.branch.io/v1/open https://bnc.lt/a/key_live", "Branch", []string{"branch.io", "bnc.lt"}},
		{"Lcom/tencent/beacon/event/UserAction;\x00https://otheve.beacon.qq.com/analytics/upload", "Tencent Beacon", []string{"com.tencent.beacon", "otheve.beacon.qq.com"}},
		{"Lcom/tencent/stat/StatService;\x00http://pingma.qq.com:80/mstat/report", "Tencent MTA", []string{"com.tencent.stat", "pingma.qq.com"}},
		{"https://other.cdn.bcebos.com/ https://graph.facebook.com/v19.0/me https://datalib.unity3d.com/ https://www.supersonic.com/ https://beacon.qq.com/", "", nil},
		{"Lcom/tencent/statistics/A;\x00Lcom/baidu/mobadx/B;\x00Lio/branches/C;\x00Lcn/jiguangx/D; myapp.link getui.company", "", nil},
	} {
		var got []string
		for _, f := range Default().File("classes.dex", []byte(c.sample)) {
			if !strings.Contains(f.Entry, c.entry) || c.entry == "" {
				t.Errorf("%q: %s in %s, want %s", c.sample, f.Match, f.Entry, c.entry)
			}
			got = append(got, f.Match)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.sample, got, c.want)
		}
	}
}

// brief is a finding as the table writes it: the match, and the line and
// column in a text file or the byte offset in another, and how many more.
func brief(f Finding) string {
	s := fmt.Sprintf("%s @%d", f.Match, f.Offset)
	if f.Line > 0 {
		s = fmt.Sprintf("%s %d:%d", f.Match, f.Line, f.Column)
	}
	if f.More > 0 {
		s += fmt.Sprintf(" +%d", f.More)
	}
	return s
}

// A domain is matched in any case and not inside a longer host name; a
// marker in its case and not inside a longer package or word; text gives
// the line and column, anything else the offset.
func TestScan(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"var u = 'DoubleClick.NET/x'", []string{"doubleclick.net 1:10"}},
		{"see doubleclick.net.", []string{"doubleclick.net 1:5"}},
		{"https://googleads.g.doubleclick.net/pagead", []string{"doubleclick.net 1:21"}},
		{"notdoubleclick.net doubleclick.network doubleclick.net.example.com doubleclick.net-x", nil},
		{"line one\n  https://adservice.google.com.hk/x\n", []string{"adservice.google.* 2:11"}},
		{"adservice.google. adservice.google.1", nil},
		{"import com.qq.e.ads.splash.SplashAD; com.qq.email", []string{"com.qq.e 1:8"}},
		{"Lcom/applovin/sdk/AppLovinSdk;", []string{"com.applovin 1:2", "AppLovinSdk 1:19"}},
		{"acom.applovin org.com.applovin com.applovinx", nil},
		{"_OBJC_CLASS_$_GADMobileAdsDelegate TTAdSdk ttadsdk MyTTAdSdk", []string{"GADMobileAds 1:15", "TTAdSdk 1:36"}},
		{"KSAdSDK KsAdSDK ksadsdk", []string{"KSAdSDK 1:1", "KsAdSDK 1:9"}},
		{"umeng.com x umeng.com y UMENG.COM", []string{"umeng.com 1:1 +2"}},
		{"<script src=\"https://connect.facebook.net/en_US/fbevents.js\">", []string{"fbevents.js 1:49"}},
		{"\x00\x01pos.baidu.com\x00", []string{"pos.baidu.com @2"}},
		{"\xff hm.baidu.com", []string{"hm.baidu.com @2"}},
		{"Kario keeps your data on the phone. No ads.", nil},
	} {
		var got []string
		for _, f := range Default().File("a.js", []byte(c.text)) {
			got = append(got, brief(f))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
	}

	found := Default().Files(map[string][]byte{"z.js": []byte("x tanx.com"), "manifest.json": []byte(`{"description": "via umeng.com"}`), "ok.txt": nil})
	if len(found) != 2 || found[0].File != "manifest.json" || !strings.Contains(found[0].Entry, "Umeng") || found[0].Kind != KindTracking ||
		!strings.HasPrefix(found[1].String(), "z.js:1:3: tanx.com [ads: ") || !strings.HasSuffix(found[1].String(), " Tanx (Alimama)]") {
		t.Fatalf("files: %+v", found)
	}
	err := &Error{Findings: found}
	if !strings.Contains(err.Error(), Section) || !strings.Contains(err.Error(), "manifest.json:1:22: umeng.com [tracking") {
		t.Fatalf("error: %v", err)
	}
	many := ""
	for _, e := range Default().List().Entries {
		for _, d := range e.Domains {
			many += strings.Replace(d, "*", "com", 1) + "\n"
		}
	}
	files := map[string][]byte{}
	for i := range 3 {
		files[fmt.Sprintf("f%d.js", i)] = []byte(many)
	}
	if found := Default().Files(files); len(found) != MaxFindings || !strings.Contains(Summary(found, 3), fmt.Sprintf("and %d more", MaxFindings-3)) {
		t.Fatalf("a package full of them: %d findings", len(found))
	}
}

// In a native module the scan names the dynamic symbol a marker is in.
func TestNativeModule(t *testing.T) {
	raw := bytes.Clone(nativetest.Build(t))
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	sec := f.Section(".dynstr")
	at := bytes.Index(raw[sec.Offset:sec.Offset+sec.Size], []byte("\x00kario_native_abi\x00"))
	if at < 0 {
		t.Fatal("no kario_native_abi in the probe's dynamic symbols")
	}
	off := int(sec.Offset) + at + 1
	copy(raw[off:], "GADMobileAdsInit")
	found := Default().File("lib/arm64/probe.so", raw)
	if len(found) != 1 || found[0].Symbol != "GADMobileAdsInit" || found[0].Offset != off || found[0].Line != 0 ||
		!strings.Contains(found[0].String(), "(dynamic symbol GADMobileAdsInit): GADMobileAds [ads") {
		t.Fatalf("%+v", found)
	}
	if found := Default().File("lib/arm64/probe.so", nativetest.Build(t)); len(found) != 0 {
		t.Fatalf("the probe itself: %+v", found)
	}
}

// Dir scans an unpacked program, not its signature.
func TestDir(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "META"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "META", "signature.json"), []byte(`{"developer": "umeng.com"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "lib", "app.js"), []byte("track('https://hm.baidu.com/hm.js')"), 0o644)
	found, err := Default().Dir(os.DirFS(dir))
	if err != nil || len(found) != 1 || brief(found[0]) != "hm.baidu.com 1:16" || found[0].File != "lib/app.js" {
		t.Fatalf("%+v %v", found, err)
	}
}

// Every built-in app and example passes the scan the store and the
// mini-program host apply: none carries advertising or tracking. Their
// tests (which carry some on purpose) do not ship.
func TestBuiltinsCarryNone(t *testing.T) {
	n := 0
	for _, root := range []string{"../apps", "../examples"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && p != root {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			n++
			if found := Default().File(filepath.ToSlash(p), raw); len(found) > 0 {
				t.Errorf("%s", Summary(found, 10))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 100 {
		t.Fatalf("only %d files in apps/ and examples/", n)
	}
}

// webkitTypes are the loads each resource-type name covers in WebKit
// (Source/WebCore/loader/ResourceLoadInfo.cpp, WPE 2.44 to 2.52); a name
// not here covers itself.
var webkitTypes = map[string][]string{
	"raw":   {"fetch", "websocket", "other", "ping"},
	"other": {"other", "ping", "csp-report"},
}

// web/blocklist.json, the browser's content blocking, is written from the
// list (make adlist): each domain and its subdomains blocked as anything a
// page loads, on any page, but not as the page itself the user opened; and
// the browser test's own rules.
func TestBrowserRules(t *testing.T) {
	want := Default().List().BrowserJSON()
	old, err := os.ReadFile("../web/blocklist.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(old, want) {
		a, b := strings.Split(string(old), "\n"), strings.Split(string(want), "\n")
		for i := range max(len(a), len(b)) {
			if i >= len(a) || i >= len(b) || a[i] != b[i] {
				t.Fatalf("web/blocklist.json is stale (make adlist); line %d:\nhas  %q\nwant %q", i+1, at(a, i), at(b, i))
			}
		}
	}
	var rules []Rule
	if err := json.Unmarshal(want, &rules); err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if err := r.Trigger.check(); err != nil {
			t.Error(err)
		}
	}
	// A load of url, of the resource type kind, in the top frame or a
	// child frame: the rules' triggers as WebKit matches them.
	blocks := func(url, kind, frame string) bool {
		for _, r := range rules {
			covers := func(names []string, v string) bool {
				return len(names) == 0 || slices.ContainsFunc(names, func(n string) bool {
					return n == v || slices.Contains(webkitTypes[n], v)
				})
			}
			if r.Action.Type == "block" && regexp.MustCompile(r.Trigger.URLFilter).MatchString(url) &&
				covers(r.Trigger.ResourceType, kind) && covers(r.Trigger.LoadContext, frame) {
				return true
			}
		}
		return false
	}
	for _, c := range []struct {
		url, kind, frame string
		want             bool
	}{
		// The vendors' own sites open, typed in or followed to.
		{"https://appsflyer.com/", "document", "top-frame", false},
		{"https://www.umeng.com/", "document", "top-frame", false},
		{"https://www.alimama.com/index.htm", "document", "top-frame", false},
		// What any page loads from them, theirs included.
		{"https://www.appsflyer.com/sdk.js", "script", "top-frame", true},
		{"https://pos.baidu.com/s?hei=250", "script", "top-frame", true},
		{"https://cpro.baidustatic.com/cpro/ui/c.js", "script", "top-frame", true},
		{"https://googleads.g.doubleclick.net/pagead/id", "fetch", "top-frame", true},
		{"https://googleads.g.doubleclick.net/pagead/ads", "document", "child-frame", true},
		{"https://tpc.googlesyndication.com/simgad/1", "image", "child-frame", true},
		{"http://doubleclick.net:8080/", "image", "top-frame", true},
		{"https://adservice.google.com.hk/adsid", "script", "top-frame", true},
		{"https://hm.baidu.com/hm.js?x", "script", "top-frame", true},
		{"https://hm.baidu.com/hm.gif?x", "image", "top-frame", true},
		{"https://www.google-analytics.com/g/collect", "ping", "top-frame", true},
		{"https://www.google-analytics.com/g/collect", "fetch", "child-frame", true},
		{"wss://alog.umeng.com/", "websocket", "top-frame", true},
		{"https://ad.doubleclick.net/clk", "popup", "top-frame", true},
		// The browser test's ad network, on the phone's loopback.
		{"http://phone-test-vendor.localhost:8791/vendor/", "document", "top-frame", false},
		{"http://phone-test-vendor.localhost:8791/vendor/sdk.js", "script", "top-frame", true},
		{"http://phone-test-vendor.localhost:8791/vendor/frame", "document", "child-frame", true},
		{"https://example.com/phone-test-ad.js", "script", "top-frame", true},
		{"https://notdoubleclick.net/", "script", "top-frame", false},
		{"https://www.baidu.com/s?wd=doubleclick.net", "document", "top-frame", false},
		{"https://www.baidu.com/img/logo.png", "image", "top-frame", false},
		{"https://example.com/", "document", "child-frame", false},
	} {
		if blocks(c.url, c.kind, c.frame) != c.want {
			t.Errorf("%s (%s in the %s) blocked: %v", c.url, c.kind, c.frame, !c.want)
		}
	}
	if last := rules[len(rules)-1]; last.Action.Type != "css-display-none" || !strings.Contains(last.Action.Selector, ".phone-test-ad") {
		t.Errorf("no hiding rule: %+v", last)
	}
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return "(end)"
}
