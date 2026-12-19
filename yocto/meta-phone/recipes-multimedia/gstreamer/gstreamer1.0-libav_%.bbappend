# The web view's AAC decoder (yocto/kas/webview.yml's zz-web-video-mp4,
# 14-tui-route-and-app-framework.md §5): FFmpeg's, through avdec_aac, the
# plugin's one element; an image without MP4 builds none of it.
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI:append = " file://0001-libav-FFmpeg-s-AAC-decoder-alone.patch"
