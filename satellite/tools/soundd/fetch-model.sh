#!/bin/sh
# Fetch YAMNet's TFLite classification model (Apache-2.0, Google; the TF Hub
# "yamnet/classification/tflite/1" file, unmodified) into build/aec/, where
# device/stage.sh picks it up for the package (aec/yamnet.tflite):
#
#	tools/soundd/fetch-model.sh
#
# The sha256 is pinned: a changed file is refused (clockd also checks the
# label list's class names when it loads the model).
set -eu
S=$(cd "$(dirname "$0")/../.." && pwd)
URL=https://storage.googleapis.com/download.tensorflow.org/models/tflite/task_library/audio_classification/android/lite-model_yamnet_classification_tflite_1.tflite
SUM=10c95ea3eb9a7bb4cb8bddf6feb023250381008177ac162ce169694d05c317de
O=$S/build/aec/yamnet.tflite
mkdir -p "$S/build/aec"
if [ -f "$O" ] && echo "$SUM  $O" | sha256sum -c - >/dev/null 2>&1; then
	echo "have $O"
	exit 0
fi
curl -fsSL -o "$O.tmp" "$URL"
echo "$SUM  $O.tmp" | sha256sum -c - >/dev/null || { rm -f "$O.tmp"; echo "sha256 mismatch: $URL" >&2; exit 1; }
mv -f "$O.tmp" "$O"
echo "fetched $O"
