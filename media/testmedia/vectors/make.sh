#!/bin/sh
# How the vectors here were made (2026-12-19, on the build host): a second
# of a tone each, coded by the reference encoders of the two formats
# FFmpeg does not encode, AMR (opencore-amr's example encoder, and
# vo-amrwbenc's for wideband) and HE-AAC (fdk-aac's aac-enc: profile 5 is
# HE-AAC, 29 HE-AAC v2). media/testmedia puts them in their containers.
# Test input only: no image has these encoders. Needs ffmpeg, a C
# compiler, make, cmake and curl; writes into DIR (default: a new
# temporary one) and prints the vectors' SHA-256.
#   sh media/testmedia/vectors/make.sh [DIR]
set -e
dir=${1:-$(mktemp -d)}
mkdir -p "$dir" && cd "$dir"
get() { curl -fsSL -o "$2" "$1"; tar -xzf "$2"; }
get https://downloads.sourceforge.net/project/opencore-amr/opencore-amr/opencore-amr-0.1.6.tar.gz opencore-amr-0.1.6.tar.gz
get https://downloads.sourceforge.net/project/opencore-amr/vo-amrwbenc/vo-amrwbenc-0.1.3.tar.gz vo-amrwbenc-0.1.3.tar.gz
get https://github.com/mstorsjo/fdk-aac/archive/refs/tags/v2.0.3.tar.gz fdk-aac-2.0.3.tar.gz
(cd opencore-amr-0.1.6 && ./configure -q --enable-examples --disable-shared && make -s)
(cd vo-amrwbenc-0.1.3 && ./configure -q --enable-example --disable-shared && make -s)
(cd fdk-aac-2.0.3 && cmake -S . -B b -DBUILD_PROGRAMS=ON -DBUILD_SHARED_LIBS=OFF >/dev/null && cmake --build b >/dev/null)
ffmpeg -v error -f lavfi -i sine=frequency=440:sample_rate=8000:duration=1 -ac 1 -c:a pcm_s16le nb.wav
ffmpeg -v error -f lavfi -i sine=frequency=1000:sample_rate=16000:duration=1 -ac 1 -c:a pcm_s16le wb.wav
ffmpeg -v error -f lavfi -i sine=frequency=1000:sample_rate=44100:duration=1 -ac 1 -c:a pcm_s16le he1.wav
ffmpeg -v error -f lavfi -i sine=frequency=1000:sample_rate=44100:duration=1 \
	-filter_complex "[0]asplit[a][b];[a][b]join=inputs=2:channel_layout=stereo" -c:a pcm_s16le he2.wav
opencore-amr-0.1.6/test/amrnb-enc -r 12200 nb.wav tone-amrnb.amr
vo-amrwbenc-0.1.3/amrwb-enc -r 12650 wb.wav tone-amrwb.awb
fdk-aac-2.0.3/b/aac-enc -t 5 -r 24000 he1.wav tone-heaac.aac
fdk-aac-2.0.3/b/aac-enc -t 29 -r 16000 he2.wav tone-heaacv2.aac
sha256sum tone-amrnb.amr tone-amrwb.awb tone-heaac.aac tone-heaacv2.aac
