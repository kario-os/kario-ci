package main

import (
	"fmt"
	"net/http"
	"strconv"
)

// The sample sites (examples/websites): a small web app's page each, at
// /web-test/site/<n>/ (1 to 9), that keeps webSiteItems records in its
// script's memory as a web app keeps its data, lists some of them and
// then says it is ready in its title ("Sample site <n> · ready"). The
// device's switching run (webswitch.script) opens five of them in turn,
// each in an app of its own, so frozen pages pile up in the background.
// ?items=<n> keeps that many records instead.

// webSiteItems: some 200 bytes a record in WebKit's JavaScript heap, about
// 30 MB, what a page of a web app like a shop's or a forum's holds of its
// own besides the engine.
const webSiteItems = 150000

// webSiteMaxItems bounds ?items=: a page never takes more than the web
// process's limit on the smallest tier.
const webSiteMaxItems = 1000000

func webSitePage(site, items int) string {
	return fmt.Sprintf(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Sample site %[1]d</title>
<style>body{font-family:sans-serif;margin:10px}li{padding:2px 0}</style></head>
<body><h1>Sample site %[1]d</h1><p id="state">Loading the site's records…</p><ul id="list"></ul>
<script>
var site = %[1]d, n = %[2]d, items = [];
for (var i = 0; i < n; i++)
	items.push({id: i, name: 'Item ' + i + ' of site ' + site, price: (i * 7919 + site * 104729) %% 100000 / 100,
		tags: ['t' + i %% 13, 's' + (i + site) %% 17]});
var list = document.getElementById('list');
for (var i = 0; i < 300 && i < n; i++) {
	var it = items[i * 499 %% n], li = document.createElement('li');
	li.textContent = it.name + ': ' + it.price.toFixed(2);
	list.appendChild(li);
}
window.siteItems = items;
document.getElementById('state').textContent = n + ' records';
document.title = 'Sample site ' + site + ' · ready';
</script></body></html>`, site, items)
}

func webTestSite(w http.ResponseWriter, r *http.Request) {
	site, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || site < 1 || site > 9 {
		http.NotFound(w, r)
		return
	}
	items := webSiteItems
	if v := r.URL.Query().Get("items"); v != "" {
		if items, err = strconv.Atoi(v); err != nil || items < 0 || items > webSiteMaxItems {
			http.Error(w, "items: 0 to "+strconv.Itoa(webSiteMaxItems), http.StatusBadRequest)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(webSitePage(site, items)))
}
