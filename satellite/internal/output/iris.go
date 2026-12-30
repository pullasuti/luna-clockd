package output

// iris is the Smart Clock with Alexa's playback profile until its speaker is
// driven: the zero profile, the one a new board gets before its hardware is
// written (TestNoneProfile). Run opens nothing, says so once and waits; Play
// ends every voice at once, so a stream fed into it never blocks; the
// latency is 0 and there is no line out. The device is card 0's TDM-C
// (hw:0,0): not opened from here yet.
var iris = profile{}
