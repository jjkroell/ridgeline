package api

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
)

// notifyOwnerOfNotice emails a node's verified owner when an admin puts the
// "repeating advert" marker on their node (on) and again when it comes off, so
// they hear about it and hear when it's cleared. No-op for unclaimed nodes, an
// unverified address, or with email off. Called only on a real change, and
// rate-limited per owner so an admin flipping the switch can't flood them.
func (s *Server) notifyOwnerOfNotice(pubkey string, on bool, rep *analytics.Repeat) {
	if !s.mailEnabled() {
		return
	}
	owner, ok, err := s.store.NodeOwner(pubkey)
	if err != nil || !ok {
		return
	}
	if !s.noticeMailLimiter.Allow(strconv.FormatInt(owner.UserID, 10)) {
		s.log.Info("node notice email rate-limited", "node", pubkey, "owner", owner.UserID)
		return
	}
	u, ok, err := s.store.GetUserByID(owner.UserID)
	if err != nil || !ok || !u.EmailVerified || u.Blocked {
		return
	}
	name := s.nodeDisplayName(pubkey)
	link := fmt.Sprintf("%s/nodes/%s", s.mail.BaseURL(), url.PathEscape(pubkey))
	footer := "You're receiving this because you own this node on Ridgeline."

	var subject string
	var paras []string // plain sentences; each becomes a paragraph
	var checks []string
	if on {
		subject = fmt.Sprintf("Your node %s keeps sending the same advert", name)
		paras = append(paras, fmt.Sprintf("Ridgeline has noticed that your node %s is sending exactly the same advert over and over.", name))
		if rep != nil {
			span := rep.LastSeen.Sub(rep.FirstSeen)
			if span < time.Minute {
				span = time.Minute
			}
			paras = append(paras, fmt.Sprintf("It has been heard %d times in the last %s, up to %d in one hour. A node normally sends a fresh advert on average once every day or two.",
				rep.Transmissions, roughDuration(span), rep.MaxPerHour))
		}
		if rep != nil && rep.ClockUnset {
			subject = fmt.Sprintf("Your node %s looks stuck restarting", name)
			paras = append(paras, "Every copy carries the time a node's clock shows just after it starts up, before it learns the real time. So it is most likely restarting over and over, and while it does that it probably isn't relaying much.")
			checks = []string{
				"Check the power first: battery voltage, the solar panel and charger, and the connections. A battery that sags when the radio transmits can reset the board every time.",
				"If the power is good, reflash the firmware or try the current release.",
			}
		} else {
			checks = []string{"Restart the node, then update or reflash the firmware if it carries on."}
		}
		paras = append(paras, "An admin has put a marker on the node on Ridgeline's maps so others can see it. You'll get another email when it comes off.")
	} else {
		subject = fmt.Sprintf("%s: the repeating-advert marker is off", name)
		paras = append(paras, fmt.Sprintf("An admin has taken the repeating-advert marker off your node %s on Ridgeline's maps.", name))
		switch {
		case rep == nil:
			paras = append(paras, "It hasn't sent a repeated advert in the last 24 hours, so it looks fixed. Thanks for sorting it out.")
		case rep.Active:
			paras = append(paras, "Heads up: it was still sending the same advert when the marker came off, so it may still need a look.")
		default:
			paras = append(paras, fmt.Sprintf("The last repeated advert was heard %s, so it looks fixed. Thanks for sorting it out.",
				rep.LastSeen.In(pacific).Format("Mon Jan 2 at 3:04 PM MST")))
		}
	}

	text := ""
	for _, p := range paras {
		text += p + "\n\n"
	}
	if len(checks) > 0 {
		text += "What to check:\n"
		for _, c := range checks {
			text += "- " + c + "\n"
		}
		text += "\n"
	}
	text += "Details: " + link + "\n\n" + footer + "\n"

	body := ""
	for _, p := range paras {
		body += "<p>" + html.EscapeString(p) + "</p>\n"
	}
	if len(checks) > 0 {
		body += "<p><strong>What to check:</strong></p>\n<ul>\n"
		for _, c := range checks {
			body += "<li>" + html.EscapeString(c) + "</li>\n"
		}
		body += "</ul>\n"
	}
	body += fmt.Sprintf(`<p><a href="%s">See the details on Ridgeline</a></p>
<p style="color:#666;font-size:13px">%s</p>`, htmlAttr(link), html.EscapeString(footer))

	s.mail.SendAsync("node-notice", u.Email, subject, text, body)
}

// roughDuration words a span for people: "40 minutes", "13 hours", "2 days".
func roughDuration(d time.Duration) string {
	switch {
	case d < 90*time.Minute:
		return fmt.Sprintf("%d minutes", int(d.Minutes()+0.5))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()+0.5))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24+0.5))
	}
}

