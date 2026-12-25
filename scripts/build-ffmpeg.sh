#!/bin/sh
# Builds a small static ffmpeg for AeroVault: it turns videos a browser can't
# play (iPhone HEVC) into ones it can, and makes trims and captions. Only the
# parts that needs are in it, and it can't use the network.
#
#   build-ffmpeg.sh <amd64|arm64|arm> <output file>      (on Ubuntu, as root)
#
# ffmpeg comes from its official GitHub mirror, x264 from Ubuntu.
set -eu
arch=$1 out=$2
[ "$arch" != arm ] || arch=armhf # Debian's name for 32-bit ARM (v7)
version=${FFMPEG_VERSION:-n8.1.4}
here=$(dpkg --print-architecture)
work=$(mktemp -d)
export DEBIAN_FRONTEND=noninteractive

apt-get update -qq
apt-get install -y -qq --no-install-recommends ca-certificates curl gcc libc6-dev make nasm pkg-config xz-utils >/dev/null
cross=
if [ "$arch" != "$here" ]; then
  case "$here/$arch" in
    amd64/arm64) tools=aarch64-linux-gnu flags="--arch=aarch64" ;;
    amd64/armhf) tools=arm-linux-gnueabihf flags="--arch=arm" ;; # the compiler already means armv7-a with an FPU
    *) echo "can't build $arch on $here" >&2; exit 1 ;;
  esac
  apt-get install -y -qq --no-install-recommends "gcc-$tools" "libc6-dev-$arch-cross" >/dev/null
  cross="--enable-cross-compile --cross-prefix=$tools- $flags --target-os=linux"
  # Ubuntu keeps its ARM packages on another server
  codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
  for s in /etc/apt/sources.list.d/ubuntu.sources; do
    grep -q '^Architectures:' "$s" || sed -i "s/^Types: .*/&\nArchitectures: $here/" "$s"
  done
  cat > /etc/apt/sources.list.d/ports.sources <<SRC
Types: deb
URIs: http://ports.ubuntu.com/ubuntu-ports
Suites: $codename $codename-updates $codename-security
Components: main universe
Architectures: $arch
Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg
SRC
  dpkg --add-architecture "$arch"
  apt-get update -qq
fi

# only x264's library and headers, not everything the package pulls in
cd "$work"
chmod 755 "$work" # apt downloads as another user
apt-get -o APT::Sandbox::User=root download -qq "libx264-dev:$arch"
dpkg -x libx264-dev_*.deb x264
x264inc=$work/x264/usr/include
x264lib=$(dirname "$(find x264 -name libx264.a)")

curl -fsSL "https://codeload.github.com/FFmpeg/FFmpeg/tar.gz/refs/tags/$version" | tar xz
cd FFmpeg-*
# x264's pkg-config file points at the wrong place: give the flags by hand
printf '#!/bin/sh\ncase "$*" in *--version*) echo 1.8;; *--exists*x264*) exit 0;; *--cflags*x264*) echo "-I%s";; *--libs*x264*) echo "-L%s -lx264 -lpthread -lm";; *) exit 1;; esac\n' \
  "$x264inc" "$work/$x264lib" > "$work/pkg-config"
chmod +x "$work/pkg-config"

./configure $cross --pkg-config="$work/pkg-config" \
  --extra-cflags="-I$x264inc" --extra-ldflags="-static -L$work/$x264lib" --extra-libs="-lpthread -lm" \
  --enable-gpl --enable-libx264 --enable-static --disable-shared --disable-autodetect \
  --disable-everything --disable-network --disable-doc --disable-debug --disable-ffplay --disable-ffprobe \
  --enable-protocol=file,pipe \
  --enable-demuxer=mov,matroska,avi,ogg,mpegts,rawvideo \
  --enable-muxer=mp4,mov,mjpeg,image2,image2pipe,null \
  --enable-decoder=hevc,h264,vp8,vp9,mpeg4,h263,mjpeg,theora,mpeg2video,prores,rawvideo,aac,aac_latm,mp3,opus,vorbis,ac3,eac3,flac,alac,amrnb,amrwb,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_f32le,pcm_alaw,pcm_mulaw,pcm_u8 \
  --enable-encoder=libx264,aac,mjpeg,wrapped_avframe,pcm_s16le \
  --enable-parser=hevc,h264,vp8,vp9,mpeg4video,h263,mjpeg,mpegvideo,aac,aac_latm,mpegaudio,opus,vorbis,ac3,flac \
  --enable-bsf=aac_adtstoasc,extract_extradata,h264_mp4toannexb,hevc_mp4toannexb,vp9_superframe_split \
  --enable-filter=scale,format,setsar,overlay,fps,transpose,hflip,vflip,rotate,null,copy,setpts,trim,aresample,aformat,anull,asetpts,atrim \
  > "$work/configure.log" || { tail -30 "$work/configure.log" ffbuild/config.log; exit 1; }
make -j"$(nproc)" ffmpeg > "$work/make.log" 2>&1 || { tail -40 "$work/make.log"; exit 1; }
mkdir -p "$(dirname "$out")"
if [ -n "$cross" ]; then "$tools-strip" -o "$out" ffmpeg; else strip -o "$out" ffmpeg; fi
ls -l "$out"
rm -rf "$work"
