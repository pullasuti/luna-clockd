// soundd: a sound classifier as a pipe filter, for clockd's sound events.
//
//	soundd [--hop 8000] [--min 0.10] [--threads 1] model.tflite
//
// stdin:  16 kHz mono signed 16-bit little-endian samples (the raw mic), any
//         block size.
// stdout: one line per window once the first window is full, flushed:
//             <window number> <class>:<score> <class>:<score> ...
//         every class at or over --min, highest first (class = the model's
//         output index; clockd has the label list). Nothing else on stdout.
// stderr: one "soundd: ..." line at start (the model's shape), errors.
//
// The model is YAMNet's TFLite classification model (waveform in, float32
// [15600] = 0.975 s, sigmoid scores [1,521] out; Apache-2.0), run on one
// thread: ~41 ms per window on the clock's Cortex-A53. A window every --hop
// samples (default 0.5 s, the hop the persistence rule was measured with).
// Exits 0 at the end of stdin.
//
// Built by tools/soundd/build-soundd.sh (TFLite from tensorflow v2.20.0,
// static aarch64 musl with zig) for size, as the clock's flash is small: the
// model's own ops only and TFLite's plain kernels. Its XNNPACK delegate would
// save 9 ms a window for 2 MB more.
#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <unistd.h>
#include <utility>
#include <vector>

#include "tensorflow/lite/interpreter.h"
#include "tensorflow/lite/kernels/builtin_op_kernels.h"
#include "tensorflow/lite/model.h"
#include "tensorflow/lite/mutable_op_resolver.h"

// addOps gives TFLite the kernels of the model's ops, up to the op versions it
// uses. TFLite's own list (BuiltinOpResolver) links the kernels of all its
// ~150 ops, 2 MB more. A model that needs another op or version doesn't
// start: TFLite names the op on stderr.
static void addOps(tflite::MutableOpResolver &r) {
	using namespace tflite;
	using namespace tflite::ops::builtin;
	r.AddBuiltin(BuiltinOperator_COMPLEX_ABS, Register_COMPLEX_ABS());
	r.AddBuiltin(BuiltinOperator_CONV_2D, Register_CONV_2D(), 1, 3);
	r.AddBuiltin(BuiltinOperator_DEPTHWISE_CONV_2D, Register_DEPTHWISE_CONV_2D(), 1, 3);
	r.AddBuiltin(BuiltinOperator_DEQUANTIZE, Register_DEQUANTIZE(), 1, 2);
	r.AddBuiltin(BuiltinOperator_FULLY_CONNECTED, Register_FULLY_CONNECTED(), 1, 4);
	r.AddBuiltin(BuiltinOperator_GATHER, Register_GATHER());
	r.AddBuiltin(BuiltinOperator_LOG, Register_LOG());
	r.AddBuiltin(BuiltinOperator_LOGISTIC, Register_LOGISTIC(), 1, 2);
	r.AddBuiltin(BuiltinOperator_MEAN, Register_MEAN(), 1, 2);
	r.AddBuiltin(BuiltinOperator_MUL, Register_MUL());
	r.AddBuiltin(BuiltinOperator_PAD, Register_PAD());
	r.AddBuiltin(BuiltinOperator_QUANTIZE, Register_QUANTIZE());
	r.AddBuiltin(BuiltinOperator_RESHAPE, Register_RESHAPE());
	r.AddBuiltin(BuiltinOperator_RFFT2D, Register_RFFT2D());
	r.AddBuiltin(BuiltinOperator_SPLIT, Register_SPLIT(), 1, 2);
	r.AddBuiltin(BuiltinOperator_STRIDED_SLICE, Register_STRIDED_SLICE());
}

static void usage() {
	fprintf(stderr, "usage: soundd [--hop samples] [--min score] [--threads n] model.tflite\n");
	exit(2);
}

// readFull reads exactly n bytes unless stdin ends: false at the end.
static bool readFull(char *p, size_t n) {
	while (n > 0) {
		ssize_t k = read(0, p, n);
		if (k <= 0) {
			return false;
		}
		p += k;
		n -= size_t(k);
	}
	return true;
}

int main(int argc, char **argv) {
	long hop = 8000;
	float minScore = 0.10f;
	int threads = 1;
	const char *path = nullptr;
	for (int i = 1; i < argc; i++) {
		std::string a = argv[i];
		if (a == "--hop" && i + 1 < argc) {
			hop = atol(argv[++i]);
		} else if (a == "--min" && i + 1 < argc) {
			minScore = float(atof(argv[++i]));
		} else if (a == "--threads" && i + 1 < argc) {
			threads = atoi(argv[++i]);
		} else if (a[0] == '-' || path) {
			usage();
		} else {
			path = argv[i];
		}
	}
	if (!path || hop < 160 || hop > 160000 || threads < 1 || threads > 4) {
		usage();
	}

	auto model = tflite::FlatBufferModel::BuildFromFile(path);
	if (!model) {
		fprintf(stderr, "soundd: cannot load %s\n", path);
		return 1;
	}
	tflite::MutableOpResolver resolver;
	addOps(resolver);
	std::unique_ptr<tflite::Interpreter> it;
	if (tflite::InterpreterBuilder(*model, resolver)(&it) != kTfLiteOk || !it) {
		fprintf(stderr, "soundd: cannot build the interpreter\n");
		return 1;
	}
	it->SetNumThreads(threads);
	if (it->AllocateTensors() != kTfLiteOk) {
		fprintf(stderr, "soundd: cannot allocate tensors\n");
		return 1;
	}
	TfLiteTensor *in = it->input_tensor(0);
	if (in->type != kTfLiteFloat32 || it->outputs().empty()) {
		fprintf(stderr, "soundd: the model needs one float32 waveform input\n");
		return 1;
	}
	const size_t win = in->bytes / sizeof(float);
	const TfLiteTensor *out = it->output_tensor(0);
	const size_t classes = out->bytes / sizeof(float);
	if (out->type != kTfLiteFloat32 || win < 1600 || classes < 1) {
		fprintf(stderr, "soundd: unexpected model shape\n");
		return 1;
	}
	fprintf(stderr, "soundd: %zu samples per window, %zu classes, hop %ld\n", win, classes, hop);

	std::vector<float> ring(win, 0.0f); // the last win samples, oldest first
	std::vector<int16_t> blk(static_cast<size_t>(hop));
	std::vector<std::pair<float, int>> hits;
	size_t have = 0; // samples seen, up to win
	unsigned long n = 0;
	for (;;) {
		if (!readFull(reinterpret_cast<char *>(blk.data()), blk.size() * sizeof(int16_t))) {
			return 0;
		}
		size_t h = blk.size();
		if (h >= win) {
			for (size_t i = 0; i < win; i++) {
				ring[i] = blk[h - win + i] / 32768.0f;
			}
		} else {
			std::memmove(ring.data(), ring.data() + h, (win - h) * sizeof(float));
			for (size_t i = 0; i < h; i++) {
				ring[win - h + i] = blk[i] / 32768.0f;
			}
		}
		have = std::min(win, have + h);
		if (have < win) {
			continue;
		}
		std::memcpy(in->data.f, ring.data(), win * sizeof(float));
		if (it->Invoke() != kTfLiteOk) {
			fprintf(stderr, "soundd: invoke failed\n");
			return 1;
		}
		const float *s = it->typed_output_tensor<float>(0);
		hits.clear();
		for (size_t c = 0; c < classes; c++) {
			if (s[c] >= minScore) {
				hits.emplace_back(s[c], int(c));
			}
		}
		std::sort(hits.begin(), hits.end(), [](auto &a, auto &b) { return a.first > b.first; });
		printf("%lu", n++);
		for (auto &p : hits) {
			printf(" %d:%.3f", p.second, p.first);
		}
		putchar('\n');
		fflush(stdout);
	}
}
