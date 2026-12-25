// pace.go holds pace.

package sshc

import (
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

const (
	usualPace = 20 * time.Millisecond
	// chaffLeast and chaffMore are how long packets with nothing in them follow the last key.
	chaffLeast = 1024 * time.Millisecond
	chaffMore  = 2048 * time.Millisecond
	// keysMax is the most that keys make at one time. More than that is a paste, and goes at once.
	keysMax = 256
)

// pace is the time between packets while somebody types. Zero is off.
func pace(conf *sshconf.Config) time.Duration {
	value := strings.ToLower(conf.Value("obscurekeystroketiming"))
	switch value {
	case "no", "false":
		return 0
	}
	if text, ok := strings.CutPrefix(value, "interval:"); ok {
		if ms, err := strconv.Atoi(text); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return usualPace
}

// paced copies keys to a host at a fixed pace, and sends chaff between them.
func paced(to io.Writer, from io.Reader, every time.Duration, chaff func() error) {
	typed := make(chan []byte)
	go func() {
		defer close(typed)
		for {
			chunk := make([]byte, 32<<10)
			n, err := from.Read(chunk)
			if n > 0 {
				typed <- chunk[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	// The reader ends only with its input, so nothing may be left for it to wait on.
	defer func() {
		go func() {
			for range typed {
			}
		}()
	}()
	var ticker *time.Ticker
	var tick <-chan time.Time
	var waiting []byte
	var until time.Time
	stop := func() {
		if ticker != nil {
			ticker.Stop()
			ticker, tick = nil, nil
		}
	}
	defer stop()
	for {
		select {
		case keys, more := <-typed:
			if !more {
				_, _ = to.Write(waiting)
				return
			}
			waiting = append(waiting, keys...)
			until = time.Now().Add(chaffLeast + rand.N(chaffMore))
			if len(waiting) > keysMax {
				stop()
			}
			if ticker != nil {
				continue
			}
			if _, err := to.Write(waiting); err != nil {
				return
			}
			if len(waiting) <= keysMax {
				ticker = time.NewTicker(every)
				tick = ticker.C
			}
			waiting = nil
		case <-tick:
			switch {
			case len(waiting) > 0:
				if _, err := to.Write(waiting); err != nil {
					return
				}
				waiting = nil
			case time.Now().After(until):
				stop()
			case chaff() != nil:
				return
			}
		}
	}
}
