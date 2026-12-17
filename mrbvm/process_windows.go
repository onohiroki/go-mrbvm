//go:build windows

package mrbvm

import (
	"os"
	"time"
)

var processClockOrigin = time.Now()

func osGetpid() int  { return os.Getpid() }
func osGetppid() int { return os.Getppid() }

func platformKill(pid, sig int) int {
	if sig == 0 {
		return 0
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return 3
	}
	if sig == 9 {
		if err := process.Kill(); err != nil {
			return 22
		}
		return 0
	}
	return 22
}

func platformWaitAvailable() bool { return false }

func platformWaitpid(pid, flags int) (int, int64, int) {
	return 0, 0, 22
}

func platformCPUTimes() (float64, float64, float64, float64) {
	elapsed := time.Since(processClockOrigin).Seconds()
	return elapsed, 0, 0, 0
}

func platformClockNow(id int64) (int64, int64, int) {
	switch id {
	case 0:
		now := time.Now()
		return now.Unix(), int64(now.Nanosecond()), 0
	case 1:
		elapsed := time.Since(processClockOrigin)
		if elapsed < 0 {
			elapsed = 0
		}
		return int64(elapsed / time.Second), int64(elapsed % time.Second), 0
	case 2, 3:
		utime, stime, _, _ := platformCPUTimes()
		total := utime + stime
		sec := int64(total)
		return sec, int64((total - float64(sec)) * 1e9), 0
	default:
		return 0, 0, 22
	}
}

func platformClockResolution(id int64) (int64, int) {
	if id < 0 || id > 3 {
		return 0, 22
	}
	return 100, 0
}
