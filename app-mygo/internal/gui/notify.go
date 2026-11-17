package gui

import (
	"log"

	"github.com/egoist/mygo"

	"github.com/vpsmaster/app-mygo/internal/core"
)

// Notify shows a system notification for the core scheduler (renewal reminders, traffic thresholds).
// Safe from any goroutine; wire it with Core.StartScheduler(app.Notify).
func (a *App) Notify(n core.Notice) {
	id := n.Kind + "-" + n.ServerID
	if a.notify != nil {
		a.notify(id, n.Text, n.Title)
		return
	}
	nt := mygo.NewNotification(mygo.NotificationOptions{ID: id, Title: n.Title, Body: n.Text})
	nt.OnClick(func() {
		if a.Win == nil {
			return
		}
		a.Win.Update(func() { a.onNotifyClick(n) })
		a.Win.Show()
		a.Win.Focus()
	})
	go func() {
		if err := nt.Show(); err != nil {
			log.Printf("notification: %v", err)
		}
	}()
	if a.Win != nil { // the numbers in the title bar and cards may have just changed
		a.Win.Update(func() { a.refreshBilling(); a.refreshTraffic(n.ServerID) })
	}
}

// onNotifyClick is what a click does: renewal reminders open the provider's page in the browser,
// everything without a URL opens the server's detail.
func (a *App) onNotifyClick(n core.Notice) {
	if n.URL != "" {
		a.open(n.URL)
		return
	}
	if _, ok := a.Core.Server(n.ServerID); ok {
		a.openDetail(n.ServerID)
	}
}
