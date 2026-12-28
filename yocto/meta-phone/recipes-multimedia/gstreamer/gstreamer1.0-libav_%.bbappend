# The web view's FFmpeg decoders (yocto/kas/webview.yml's zz-web-video,
# 14-tui-route-and-app-framework.md §5): those of the formats phones play
# that no other element of the image decodes, the plugin's only elements.
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " file://0001-libav-FFmpeg-s-decoders-of-the-formats-phones-play-alone.patch"
