# phone-webview, and kariosink, its web processes' GStreamer audio sink
# (gstreamer-1.0/ beside it, sound.c). Cross builds pass CC, CFLAGS,
# LDFLAGS and PKG_CONFIG; O is the output directory.
PKG_CONFIG ?= pkg-config
PKGS := wpe-webkit-2.0 wpebackend-fdo-1.0 wayland-server glib-2.0 gstreamer-1.0 egl glesv2 gbm libdrm
O ?= .
CFLAGS ?= -O2

all: $(O)/phone-webview $(O)/gstreamer-1.0/libgstkariosink.so

$(O)/phone-webview: phone-webview.c view.c sound.c gpu.c view.h gpu.h bounds.h framestats.h soundring.h $(O)/scripts.h
	$(CC) $(CFLAGS) -Wall -Wextra -I$(O) $(shell $(PKG_CONFIG) --cflags $(PKGS)) $(LDFLAGS) \
	    -o $@ phone-webview.c view.c sound.c gpu.c $(shell $(PKG_CONFIG) --libs $(PKGS)) -lm

$(O)/gstreamer-1.0/libgstkariosink.so: kariosink.c soundring.h
	mkdir -p $(O)/gstreamer-1.0
	$(CC) $(CFLAGS) -Wall -Wextra -fPIC -shared $(shell $(PKG_CONFIG) --cflags gstreamer-audio-1.0) $(LDFLAGS) \
	    -o $@ kariosink.c $(shell $(PKG_CONFIG) --libs gstreamer-audio-1.0)

$(O)/scripts.h: scripts.sh nav.js bridge.js call.js mediaoff.js touch.js $(wildcard locale/*.json)
	sh scripts.sh nav.js bridge.js call.js mediaoff.js touch.js locale/*.json > $@

clean:
	rm -rf $(O)/phone-webview $(O)/scripts.h $(O)/gstreamer-1.0

.PHONY: all clean
