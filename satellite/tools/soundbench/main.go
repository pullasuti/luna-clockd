// soundbench measures how fast clockd's TFLite interpreter (zserge
// microwakeword, pure Go, int8) runs a model on this machine: the
// multiply-adds of one Invoke (counted from the graph: CONV_2D,
// DEPTHWISE_CONV_2D, FULLY_CONNECTED) and the time it takes, so the cost of a
// bigger model (a sound-event classifier) can be estimated from the wake word
// models the clock already runs. A research tool for the sound-events spike
// (TODO "Sound events"); nothing in clockd uses it.
//
//	soundbench [-n 2000] model.tflite...
//
// Build for the clock: CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o build/soundbench-arm64 ./tools/soundbench
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"github.com/zserge/microwakeword/interpreter"
	"github.com/zserge/microwakeword/model"
)

// macs counts the multiply-adds of one pass through subgraph 0 (the ones a
// wake word model does per step; the init subgraph runs once).
func macs(m *model.Model) (total int64, ops map[string]int) {
	sg := m.Subgraphs[0]
	ops = map[string]int{}
	for _, op := range sg.Operators {
		name := model.OpName(op.OpCode)
		ops[name]++
		if len(op.Outputs) == 0 || len(op.Inputs) < 2 {
			continue
		}
		out := sg.Tensors[op.Outputs[0]].Shape
		filt := sg.Tensors[op.Inputs[1]].Shape
		switch name {
		case "CONV_2D": // out [1,H,W,Co], filter [Co,kH,kW,Ci]
			if len(out) == 4 && len(filt) == 4 {
				total += int64(out[1]) * int64(out[2]) * int64(out[3]) * int64(filt[1]) * int64(filt[2]) * int64(filt[3])
			}
		case "DEPTHWISE_CONV_2D": // out [1,H,W,C], filter [1,kH,kW,C]
			if len(out) == 4 && len(filt) == 4 {
				total += int64(out[1]) * int64(out[2]) * int64(out[3]) * int64(filt[1]) * int64(filt[2])
			}
		case "FULLY_CONNECTED": // filter [out, in]
			if len(filt) == 2 {
				total += int64(filt[0]) * int64(filt[1])
			}
		}
	}
	return total, ops
}

func main() {
	n := flag.Int("n", 2000, "invocations to time")
	flag.Parse()
	for _, path := range flag.Args() {
		m, err := model.LoadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, path, err)
			continue
		}
		mac, ops := macs(m)
		in, err := interpreter.New(m)
		if err != nil {
			fmt.Fprintln(os.Stderr, path, err)
			continue
		}
		sg := m.Subgraphs[0]
		inSize := model.TensorSize(sg.Tensors[sg.Inputs[0]].Shape)
		buf := make([]int8, inSize)
		for i := range buf {
			buf[i] = int8(rand.Intn(256) - 128)
		}
		for i := 0; i < 50; i++ { // warm-up
			in.SetInput(buf)
			in.Invoke()
		}
		t0 := time.Now()
		for i := 0; i < *n; i++ {
			in.SetInput(buf)
			if err := in.Invoke(); err != nil {
				fmt.Fprintln(os.Stderr, path, err)
				break
			}
		}
		per := time.Since(t0) / time.Duration(*n)
		rate := float64(mac) / per.Seconds() / 1e6
		fmt.Printf("%-22s in %-14v MAC/step %8d  %8.1f us/step  %7.1f MMAC/s  ops %v\n",
			filepath.Base(path), sg.Tensors[sg.Inputs[0]].Shape, mac, float64(per.Nanoseconds())/1e3, rate, ops)
	}
}
