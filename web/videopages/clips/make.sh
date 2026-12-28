#!/bin/sh
# Makes the MP4 pages' clips (web/videopages) here: two seconds of FFmpeg's
# test picture, 640x360 at 25 frames a second, with a page's tone
# (videopages.go's BilibiliHz, DASHHz, HLSHz, ToneHz). Needs an ffmpeg with
# libx264, libx265 and its own aac encoder (ffmpeg 6.1.1 made the committed
# ones); each file must stay under 512 KiB (scripts/binary-check.py).
set -eu
cd "$(dirname "$0")"
pic="-f lavfi -i testsrc2=size=640x360:rate=25:duration=2"
tone() { echo "sine=frequency=$1:sample_rate=$2:duration=${3:-2}"; }
ff() { ffmpeg -nostdin -hide_banner -loglevel error -y "$@"; }
rm -f ./*.mp4 ./*.m4a ./*.mpd ./*.m3u8 ./*.m2ts
# bilibili's mobile page: a progressive MP4, H.264 High and AAC-LC, its
# index first (faststart), as bilibili's 360p file (-16.mp4).
# shellcheck disable=SC2086
ff $pic -f lavfi -i "$(tone 440 44100)" \
	-c:v libx264 -profile:v high -pix_fmt yuv420p -g 25 -b:v 160k -maxrate 200k -bufsize 400k \
	-c:a aac -b:a 64k -ac 2 -movflags +faststart -shortest bilibili-1-16.mp4
# DASH over MSE: a file a representation (HEVC, H.264 High, AAC-LC), its
# segments of a second listed by byte ranges after the initialization's.
# shellcheck disable=SC2086
ff $pic -f lavfi -i "$(tone 550 48000)" -map 0:v -map 0:v -map 1:a \
	-c:v:0 libx265 -tag:v:0 hvc1 -x265-params log-level=error:keyint=25:min-keyint=25 -b:v:0 120k -pix_fmt yuv420p \
	-c:v:1 libx264 -profile:v:1 high -pix_fmt yuv420p -g 25 -keyint_min 25 -sc_threshold 0 -b:v:1 160k \
	-c:a aac -b:a 64k -ac 2 \
	-f dash -single_file 1 -single_file_name 'dash-$RepresentationID$.$ext$' -seg_duration 1 -use_template 0 -use_timeline 0 \
	-adaptation_sets "id=0,streams=v id=1,streams=a" dash.mpd
# HLS: MPEG-TS segments of a second, H.264 Main and AAC-LC (.m2ts: the
# repository's checks take .ts for TypeScript).
# shellcheck disable=SC2086
ff $pic -f lavfi -i "$(tone 770 44100)" \
	-c:v libx264 -profile:v main -pix_fmt yuv420p -g 25 -keyint_min 25 -sc_threshold 0 -b:v 160k \
	-c:a aac -b:a 64k -ac 2 -shortest \
	-f hls -hls_time 1 -hls_playlist_type vod -hls_segment_filename 'hls-%d.m2ts' hls.m3u8
# The sound page's AAC (phone-chatsrv's /web-test/sound/?aac): a second of
# its tone alone, AAC-LC in MP4.
ff -f lavfi -i "$(tone 660 48000 1)" -c:a aac -b:a 64k -movflags +faststart tone660.m4a
ls -l
