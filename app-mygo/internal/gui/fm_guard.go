package gui

import (
	"fmt"
	"log"
	"runtime/debug"
	"time"
)

// A panic in a goroutine, or in a callback of the UI thread, ends the whole app. The file window reads folders in
// goroutines and draws rows of whatever they hold, so the two places where it enters that code catch a panic, log it
// with its stack, and say so in the window: the folder shows an error line and the rest of the app goes on.

// fmGuard runs fn and turns a panic in it into an error.
func fmGuard(what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("file window: %s: panic: %v\n%s", what, r, debug.Stack())
			err = fmt.Errorf(tr("内部错误：%v"), r)
		}
	}()
	return fn()
}

// viewGuard is deferred by the window's view: a panic while drawing is logged and said under the panes.
func (fw *fmWin) viewGuard() {
	if r := recover(); r != nil {
		log.Printf("file window: drawing: panic: %v\n%s", r, debug.Stack())
		fw.say(fmt.Sprintf(tr("文件窗口出错：%v（已记录，可以关闭后重新打开）"), r))
		fw.noteAt = time.Now()
	}
}
