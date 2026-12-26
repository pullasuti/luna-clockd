Licenses of the third-party parts in a clockd package
=====================================================

All of these texts are built into clockd: the web UI shows them (footer,
Licenses: /licenses.txt), `clockd -licenses` prints them, and every release
has them as clockd-<version>-licenses.txt beside the package.

clockd itself is GPL-3.0-or-later (clockd-LICENSE.txt here, LICENSE in the
repository). The Go modules compiled into the clockd binary are listed with
their license texts in THIRD_PARTY_LICENSES. This folder covers the rest of
the package: the helper programs, the wake word models and the certificate
bundle embedded in the clockd binary.

Helper programs (static aarch64 binaries, built with zig from the sources
below by satellite/tools/build-helpers.sh of the clockd repository; every one
links musl libc from zig 0.16.0). A 32-bit ARM package carries aec/apmd only,
built from the same sources (tools/aec/build-apmd.sh --armv7):

  bin/busybox         BusyBox 1.38.0, GPL-2.0-only           busybox-LICENSE.txt
                      unmodified; our build configuration is in
                      satellite/tools/toolbox/build.sh
  bin/dropbearmulti   Dropbear 2026.94, MIT                  dropbear-LICENSE.txt
                      with its bundled LibTomCrypt (public   dropbear-libtomcrypt-LICENSE.txt
                      domain / WTFPL) and LibTomMath         dropbear-libtommath-LICENSE.txt
                      (public domain)
                      our compile-time options:
                      satellite/tools/toolbox/patches/dropbear-localoptions.h
  bin/iptables        iptables 1.8.10, GPL-2.0              iptables-COPYING.txt
                      unmodified; configure options in
                      satellite/tools/firewall/build-iptables.sh
  aec/apmd            our apmd.cpp (GPL-3.0-or-later, part of clockd), linked with
                      webrtc-audio-processing (freedesktop,  webrtc-audio-processing-COPYING.txt
                      commit d0569cfa50c1858ee279d77b3fc8870be6902441, BSD-3-Clause)
                                                             webrtc-LICENSE.txt
                                                             webrtc-PATENTS.txt
                      and its bundled third-party code       webrtc-fft-LICENSE.txt
                                                             webrtc-rnnoise-COPYING.txt
                                                             webrtc-pffft-LICENSE.txt
                                                             webrtc-ooura-LICENSE.txt
                                                             webrtc-spl_sqrt_floor-LICENSE.txt
                      Abseil 20240722.0, Apache-2.0          abseil-cpp-LICENSE.txt
                      LLVM libc++, libc++abi, libunwind      libcxx-LICENSE.txt
                      (Apache-2.0 WITH LLVM-exception)       libcxxabi-LICENSE.txt
                                                             libunwind-LICENSE.txt
  bin/soundd          our soundd.cpp (GPL-3.0-or-later, part of clockd; the
                      sound events), linked with
                      TensorFlow Lite 2.20.0, Apache-2.0     tensorflow-LICENSE.txt
                      and what its CMake build fetches:
                      cpuinfo, BSD-2-Clause                  cpuinfo-LICENSE.txt
                      ruy, Apache-2.0                        ruy-LICENSE.txt
                      gemmlowp, Apache-2.0                   gemmlowp-LICENSE.txt
                      Ooura FFT (fft2d), its own permissive  fft2d-readme.txt
                      license (Copyright Takuya OOURA)
                      FlatBuffers, Apache-2.0                flatbuffers-LICENSE.txt
                      Eigen (headers, EIGEN_MPL2_ONLY),      eigen-MPL-2.0.txt
                      MPL-2.0: unmodified headers, source at
                      https://gitlab.com/libeigen/eigen
                      commit 4c38131a16803130b66266a912029504f2cf23cd
                      (pinned in TFLite's
                      tools/cmake/modules/eigen.cmake)
                      ml_dtypes (headers), Apache-2.0        ml_dtypes-LICENSE.txt
                      Abseil (TFLite's pinned commit),       abseil-cpp-LICENSE.txt
                      Apache-2.0
  all of the above    musl libc (MIT)                        musl-COPYRIGHT.txt

Optional tools (not in the package; install-clock.sh --tools):
  strace 6.19 (LGPL-2.1-or-later)                            strace-COPYING.txt
  tcpdump 4.99.7, libpcap 1.10.7 (BSD-3-Clause)              tcpdump-LICENSE.txt
                                                             libpcap-LICENSE.txt

Wake word models (models/*.tflite, *.json): the ESPHome micro_wake_word model
collection, Copyright 2024-2026 Open Home Foundation, Apache-2.0
(https://github.com/esphome/micro-wake-word-models), unmodified.
                                                             micro-wake-word-models-LICENSE.txt
                                                             micro-wake-word-models-NOTICE.txt

Sound model (aec/yamnet.tflite, for bin/soundd): YAMNet, Google's TF Hub
"yamnet/classification/tflite/1", Apache-2.0 (the Apache-2.0 text is
tensorflow-LICENSE.txt), unmodified. The 521 class names in it (and the ones
clockd checks) come from the AudioSet ontology, Google Inc., CC BY-SA 4.0,
https://research.google.com/audioset/ (https://github.com/audioset/ontology).

Data embedded in the clockd binary:

  internal/certs/cacert.pem  Mozilla CA certificate bundle,  mozilla-ca-bundle-MPL-2.0.txt
                      MPL-2.0: the root certificates that
                      HTTPS is verified with, next to the
                      firmware's own. curl's conversion of
                      Mozilla's certdata.txt, unmodified;
                      the file is its own Source Code Form
                      https://curl.se/ca/cacert.pem
                      Certificate data from Mozilla as of: Thu Nov  5 04:12:01 2026 GMT
                      sha256 427c064216761a1e72a8b30f0d954d08cb6e4435a82091fb865afd20c8497285
                      (118 certificates; refreshed and checked by
                      satellite/internal/certs/update.sh)

Code adapted into clockd (EchoLocal, MIT License,
  Copyright (c) 2026 Yuri Gelfand,               echolocal-LICENSE.txt
  https://github.com/ygelfand/echolocal):
  satellite/internal/output/dot.go   a speaker mixer sequence (the
                      vendor HAL's, as EchoLocal recorded it) and its
                      speaker volume curve; marked at the code
  satellite/internal/localmic/arrayroute.go   the mixer controls that
                      connect a microphone array

Code adapted into clockd (TECHO5, MIT License,
  Copyright (c) 2026 TECHO5 contributors,        techo5-LICENSE.txt
  https://github.com/HuskerMinion/techo5):
  satellite/internal/output/donut.go   speaker and headphone mixer
                      sequences (the vendor's) and a volume curve;
                      TECHO5 credits echo-dot-assist by Gamer92000
                      (MIT) for finding the two routes,
                      https://github.com/Gamer92000/echo-dot-assist
  satellite/internal/localmic/tdm.go   the mixer controls that connect
                      four microphones
  satellite/internal/localmic/arrayroute.go   the converters' channel
                      mutes, and each control written the other way first

Hardware facts (no code) also come from EchoLocal and from techo5-dot (MIT,
  https://github.com/HuskerMinion/techo5-dot); the code says so where it
  uses them.

Source code
-----------

The exact upstream sources (sha256 as in satellite/tools/sources.sh, which the
build scripts check them against):

  busybox-1.38.0.tar.bz2    https://busybox.net/downloads/busybox-1.38.0.tar.bz2
    34f9ea6ff8636f2c9241153b9114eefa9e65674a45318ae1ef95bb5f31c53bb2
  iptables-1.8.10.tar.xz    https://www.netfilter.org/projects/iptables/files/iptables-1.8.10.tar.xz
    5cc255c189356e317d070755ce9371eb63a1b783c34498fb8c30264f3cc59c9c
  dropbear-2026.94.tar.bz2  https://matt.ucc.asn.au/dropbear/releases/dropbear-2026.94.tar.bz2
    e098034a843699200c8c977a991fff73159735bf795d5f72ef672c41a6b1ae81
  webrtc-audio-processing   https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing.git
    commit d0569cfa50c1858ee279d77b3fc8870be6902441
  abseil-cpp-20240722.0.tar.gz  https://github.com/abseil/abseil-cpp/releases/download/20240722.0/abseil-cpp-20240722.0.tar.gz
    f50e5ac311a81382da7fa75b97310e4b9006474f9560ac46f54a9967f07d4ae3
  tensorflow v2.20.0        https://github.com/tensorflow/tensorflow (tag v2.20.0,
    commit 72fbba3d20f4616d7312b5e2b7f79daf6e82f2fa; its dependencies at the
    commits its tensorflow/lite/tools/cmake/modules/*.cmake pin)
  lite-model_yamnet_classification_tflite_1.tflite
    https://storage.googleapis.com/download.tensorflow.org/models/tflite/task_library/audio_classification/android/lite-model_yamnet_classification_tflite_1.tflite
    10c95ea3eb9a7bb4cb8bddf6feb023250381008177ac162ce169694d05c317de
    (pinned in satellite/tools/soundd/fetch-model.sh)
  musl, libc++, libc++abi, libunwind: as bundled in zig 0.16.0
    https://ziglang.org/download/
  cacert.pem                https://curl.se/ca/cacert.pem
    427c064216761a1e72a8b30f0d954d08cb6e4435a82091fb865afd20c8497285
    (the sha256 curl publishes for it, checked by satellite/internal/certs/update.sh
    when it refreshes the file; the Go test in that directory checks the pin)

For the GPL programs (BusyBox, iptables), every release page that offers a
clockd package also offers clockd-<version>-third-party-sources.tar.gz: the
upstream source tarballs above together with the build scripts and options
used, so the binaries can be rebuilt from it. If that file is ever missing,
ask through the project's issue tracker and you will be sent it; this offer
is valid for three years from the release.
