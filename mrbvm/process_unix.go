//go:build !windows

package mrbvm

import (
	"os"
	"syscall"
	"time"
)

var processClockOrigin = time.Now()

func osGetpid() int  { return os.Getpid() }
func osGetppid() int { return os.Getppid() }

func platformKill(pid, sig int) int {
	if err := syscall.Kill(pid, syscall.Signal(sig)); err != nil {
		if errno, ok := err.(syscall.Errno); ok {
			return int(errno)
		}
		return 22
	}
	return 0
}

func platformWaitAvailable() bool { return true }

func platformWaitpid(pid, flags int) (int, int64, int) {
	options := 0
	if flags&1 != 0 {
		options |= syscall.WNOHANG
	}
	if flags&2 != 0 {
		options |= syscall.WUNTRACED
	}
	var status syscall.WaitStatus
	result, err := syscall.Wait4(pid, &status, options, nil)
	if err != nil {
		if errno, ok := err.(syscall.Errno); ok {
			return 0, 0, int(errno)
		}
		return 0, 0, 22
	}
	return result, int64(status), 0
}

func timevalSeconds(tv syscall.Timeval) float64 {
	return float64(tv.Sec) + float64(tv.Usec)/1e6
}

func platformCPUTimes() (float64, float64, float64, float64) {
	var self, children syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &self); err != nil {
		return 0, 0, 0, 0
	}
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &children); err != nil {
		return timevalSeconds(self.Utime), timevalSeconds(self.Stime), 0, 0
	}
	return timevalSeconds(self.Utime), timevalSeconds(self.Stime),
		timevalSeconds(children.Utime), timevalSeconds(children.Stime)
}

func platformClockNow(id int64) (int64, int64, int) {
	switch id {
	case 0: // CLOCK_REALTIME
		now := time.Now()
		return now.Unix(), int64(now.Nanosecond()), 0
	case 1: // CLOCK_MONOTONIC
		elapsed := time.Since(processClockOrigin)
		if elapsed < 0 {
			elapsed = 0
		}
		return int64(elapsed / time.Second), int64(elapsed % time.Second), 0
	case 2, 3: // process / thread CPU time
		utime, stime, _, _ := platformCPUTimes()
		total := utime + stime
		sec := int64(total)
		nsec := int64((total - float64(sec)) * 1e9)
		if nsec < 0 {
			nsec = 0
		}
		return sec, nsec, 0
	default:
		return 0, 0, 22
	}
}

func platformClockResolution(id int64) (int64, int) {
	if id < 0 || id > 3 {
		return 0, 22
	}
	return 1, 0
}
