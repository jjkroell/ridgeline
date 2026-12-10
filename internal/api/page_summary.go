package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // the summaries give Pacific times; don't depend on the image having zoneinfo

	"github.com/jjkroell/ridgeline/internal/store"
)

// Page summaries: a short, current description of what each data page shows,
// written by the server so every visitor and every search engine sees the same
// text whether or not the page's own data has loaded. The data pages fill
// themselves from /api/, which robots.txt keeps search engines out of, so
// without this a crawler's rendered copy of /nodes is an empty table.
//
// The text is visible to people too (a live line in the page header and a
// collapsed "About this page" section at the bottom): showing crawlers text
// that visitors can't see is cloaking, which Google penalises.
//
// The shell carries the summary for the page it was served for (see
// shareHead); the app fetches /api/page-summary for pages it navigates to.

// pageSummaryTTL is how long one set of mesh figures is reused. Every HTML
// page load reads it, so it must never cost a DB round trip per request.
const pageSummaryTTL = time.Minute

// pageSummaryListMax caps the names listed in a summary.
const pageSummaryListMax = 40

type pageSummary struct {
	Path      string   `json:"path"`
	Live      string   `json:"live,omitempty"`
	About     []string `json:"about,omitempty"`
	ListTitle string   `json:"listTitle,omitempty"`
	List      []string `json:"list,omitempty"`
	Updated   string   `json:"updated"`
}

// meshFacts are the figures the summaries quote, read from data the server
// already keeps cheap: the cached node list, the small observers table and the
// in-memory observation counter.
type meshFacts struct {
	at                       time.Time
	heard24, heard7, heard30 int
	roles24, roles30         map[string]int
	located30, repeaters7    int
	hashSizes                map[int]int
	recent                   []store.Node // heard in 30 days, newest first
	observers                []store.Observer
	observers24              int
	areas                    []string
	observations             int
	lastPacket               time.Time
}

type summaryCache struct {
	mu    sync.Mutex // held across a refresh, so concurrent misses share one
	facts *meshFacts
}

func (s *Server) meshFacts() (*meshFacts, error) {
	c := &s.summaryCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.facts != nil && time.Since(c.facts.at) < pageSummaryTTL {
		return c.facts, nil
	}
	nodes, err := s.recentNodes()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	f := &meshFacts{at: now, roles24: map[string]int{}, roles30: map[string]int{}, hashSizes: map[int]int{}, recent: nodes}
	for _, n := range nodes {
		t, err := time.Parse(time.RFC3339Nano, n.LastSeen)
		if err != nil {
			continue
		}
		role := seoRoleWord(n.Role)
		f.heard30++
		f.roles30[role]++
		if n.HasLocation && !n.GpsSuspect {
			f.located30++
		}
		if n.HashSize >= 1 && n.HashSize <= 3 {
			f.hashSizes[n.HashSize]++
		}
		if now.Sub(t) <= 7*24*time.Hour {
			f.heard7++
			if role == "repeater" {
				f.repeaters7++
			}
		}
		if now.Sub(t) <= 24*time.Hour {
			f.heard24++
			f.roles24[role]++
		}
	}
	if obs, err := s.store.ListObservers(); err == nil {
		seenArea := map[string]bool{}
		for _, o := range obs {
			t, err := time.Parse(time.RFC3339Nano, o.LastSeen)
			if err != nil || now.Sub(t) > 30*24*time.Hour {
				continue
			}
			f.observers = append(f.observers, o)
			if now.Sub(t) <= 24*time.Hour {
				f.observers24++
			}
			if a := areaName(o.Region); a != "" && !seenArea[a] {
				seenArea[a] = true
				f.areas = append(f.areas, a)
			}
		}
		sort.Strings(f.areas)
	}
	if st, err := s.store.Stats(); err == nil {
		f.observations = st.Observations
		if t, err := time.Parse(time.RFC3339Nano, st.LastPacketAt); err == nil {
			f.lastPacket = t
		}
	}
	c.facts = f
	return f, nil
}

// areaName turns an observer's region code (an airport code, by MeshCore
// convention) into the place a reader would search for.
func areaName(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	names := map[string]string{
		"YVR": "Vancouver", "YCD": "Nanaimo", "YYJ": "Victoria", "YXX": "Abbotsford",
		"YQQ": "Comox Valley", "YBL": "Campbell River", "YPW": "Powell River",
		"YAZ": "Tofino", "YPB": "Port Alberni", "YDC": "Princeton", "YWH": "Victoria",
		"YHE": "Hope", "YKA": "Kamloops", "YLW": "Kelowna", "CXH": "Vancouver",
		"YNJ": "Langley", "YZT": "Port Hardy", "YGB": "Gillies Bay", "YSE": "Squamish",
		"YWS": "Whistler", "SEA": "Seattle", "BLI": "Bellingham",
	}
	return names[code]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%s %s", commas(n), many)
}

func commas(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// joinAnd joins items as "a, b and c".
func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// roleBreakdown lists the role counts largest first: "98 repeaters, 180 companion radios and 4 room servers".
func roleBreakdown(roles map[string]int) string {
	type rc struct {
		role string
		n    int
	}
	var list []rc
	for r, n := range roles {
		if n > 0 {
			list = append(list, rc{r, n})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].role < list[j].role
	})
	parts := make([]string, len(list))
	for i, x := range list {
		parts[i] = plural(x.n, x.role, x.role+"s")
	}
	return joinAnd(parts)
}

var pacific = func() *time.Location {
	if loc, err := time.LoadLocation("America/Vancouver"); err == nil {
		return loc
	}
	return time.UTC
}()

// pacificTime formats t like "4:40 pm PST on 10 Dec 2026".
func pacificTime(t time.Time) string {
	t = t.In(pacific)
	return strings.Replace(t.Format("3:04 pm MST on 2 Jan 2006"), "PM", "pm", 1)
}

// pageSummaryFor builds the summary for one of the data pages, or nil for any
// other path (explainers, contact, accounts and node pages carry their own text).
func (s *Server) pageSummaryFor(path string) *pageSummary {
	f, err := s.meshFacts()
	if err != nil || f == nil {
		return nil
	}
	sum := &pageSummary{Path: path, Updated: f.at.Format(time.RFC3339)}
	asOf := "As of " + pacificTime(f.at) + ": "
	where := "across " + seoRegion
	network := fmt.Sprintf("Over the last 30 days Ridgeline has heard %s on the mesh: %s. %s of them have shared a location.",
		plural(f.heard30, "node", "nodes"), roleBreakdown(f.roles30), commas(f.located30))
	observersLine := plural(f.observers24, "observer station", "observer stations") + " reported packets in the last 24 hours"
	if len(f.observers) != f.observers24 {
		observersLine += fmt.Sprintf(" (%s in the last 30 days)", commas(len(f.observers)))
	}
	observersLine += "."
	if len(f.areas) > 0 {
		observersLine += " They listen from around " + joinAnd(f.areas) + "."
	}

	switch path {
	case "/":
		sum.Live = fmt.Sprintf("%s%s heard in the last 24 hours, including %s, reported by %s.",
			asOf, plural(f.heard24, "node", "nodes"), plural(f.roles24["repeater"], "repeater", "repeaters"),
			plural(f.observers24, "observer station", "observer stations"))
		sum.About = []string{
			"Ridgeline is a live observatory for the MeshCore LoRa mesh " + where + ". MeshCore is an off-grid text messaging network: low-cost LoRa radios pass messages hop to hop through repeaters on hilltops and rooftops, with no internet or cell service. The coastal BC mesh runs on 909.000 MHz.",
			network + " " + observersLine,
			"The overview shows the mesh's pulse at a glance: how many nodes are on the air, the newest packets, recent channel messages and the busiest repeaters. The node directory, coverage map, live feed, analytics and topology pages each go deeper into one part of it.",
		}
	case "/nodes":
		sum.Live = fmt.Sprintf("%s%s heard in the last 24 hours (%s) and %s in the last 30 days.",
			asOf, plural(f.heard24, "node", "nodes"), roleBreakdown(f.roles24), commas(f.heard30))
		sum.About = []string{
			"This directory lists every MeshCore node heard on the mesh " + where + ": repeaters that relay traffic, companion radios people message from, room servers that hold conversations, and sensors. A node is heard when it sends an advert or relays a packet that one of Ridgeline's observers picks up.",
			network,
			"Each node's own page shows its adverts, the packets it has relayed, which observers hear it and how well, and its neighbours on the mesh. Repeater owners can claim their node to add notes and manage how its location is shown.",
		}
		sum.ListTitle = "Heard most recently"
		for i, n := range f.recent {
			if i == pageSummaryListMax {
				break
			}
			name := cleanShareText(n.Name, 60)
			if name == "" {
				name = "Node " + n.PublicKey[:8]
			}
			sum.List = append(sum.List, name+" — "+seoRoleWord(n.Role))
		}
	case "/map":
		sum.Live = fmt.Sprintf("%s%s of the %s heard in the last 30 days are on the map.",
			asOf, commas(f.located30), plural(f.heard30, "node", "nodes"))
		sum.About = []string{
			"The coverage map places the MeshCore mesh's repeaters, companion radios and room servers " + where + ", using the locations their owners share in their adverts. Nodes without a location, or with one that can't be right, are left off the map.",
			"Lines between nodes are radio links Ridgeline has actually observed: packets one node relayed and the next one heard. Together they show where a message can travel today and where the gaps are.",
			network,
		}
	case "/live", "/live-map":
		last := ""
		if !f.lastPacket.IsZero() {
			last = " The most recent packet arrived at " + pacificTime(f.lastPacket) + "."
		}
		sum.Live = fmt.Sprintf("%s%s are reporting, and they have logged %s packet receptions in total.%s",
			asOf, plural(f.observers24, "observer station", "observer stations"), commas(f.observations), last)
		if path == "/live" {
			sum.About = []string{
				"The live feed shows MeshCore packets " + where + " as Ridgeline's observers hear them: node adverts, public and hashtag channel messages, traces, path updates and acknowledgements. Private messages stay encrypted; only their routing is visible.",
				"Each packet shows the route it took through the repeaters, which observers heard it and how strongly. It is the quickest way to check whether a new repeater is on the air or whether a message got out.",
				observersLine,
			}
		} else {
			sum.About = []string{
				"The live signal map draws MeshCore packets " + where + " as they are heard: each transmission lights up the repeaters and links it crossed, so you can watch traffic move across the mesh in real time.",
				"It is built from the same packets as the live feed. A repeater that never lights up may be off the air or out of reach of the observers.",
				observersLine,
			}
		}
	case "/analytics":
		var sizes []string
		for _, k := range []int{1, 2, 3} {
			if n := f.hashSizes[k]; n > 0 {
				sizes = append(sizes, fmt.Sprintf("%s %d-byte", commas(n), k))
			}
		}
		sum.Live = fmt.Sprintf("%s%s heard in the last 24 hours and %s active in the last 7 days.",
			asOf, plural(f.heard24, "node", "nodes"), plural(f.repeaters7, "repeater", "repeaters"))
		sum.About = []string{
			"Mesh analytics measure the health of the MeshCore network " + where + ": traffic over time, the busiest repeaters, link quality between nodes, how many hops messages take and the path hash sizes in use.",
			network,
		}
		if len(sizes) > 0 {
			sum.About = append(sum.About, "Path hash IDs in use among the nodes heard in the last 30 days: "+joinAnd(sizes)+". Larger IDs make routes less ambiguous on a busy mesh; see the multi-byte hash ID guide.")
		}
	case "/topology":
		sum.Live = fmt.Sprintf("%s%s active in the last 7 days form the mesh's relay backbone.",
			asOf, plural(f.repeaters7, "repeater", "repeaters"))
		sum.About = []string{
			"The topology view shows which MeshCore repeaters " + where + " hand traffic to one another, inferred from the flood paths of the packets Ridgeline's observers hear. Strong, frequent hand-offs form the backbone; thin links are paths that work only some of the time.",
			network,
		}
	case "/channels":
		sum.Live = fmt.Sprintf("%s%s heard in the last 24 hours, %s of them companion radios that can post to channels.",
			asOf, plural(f.heard24, "node", "nodes"), commas(f.roles24["companion radio"]))
		sum.About = []string{
			"Channels are MeshCore's group chats. The Public channel and hashtag channels are open to anyone with a radio on the mesh " + where + ", and Ridgeline shows the messages its observers hear on them, with the route each one took.",
			"Private channels use a secret key and stay encrypted. Ridgeline only shows a private channel if you open a link that carries its key, and that key never leaves your browser.",
		}
	case "/observers":
		live, _, _ := strings.Cut(observersLine, ". ")
		sum.Live = asOf + strings.TrimSuffix(live, ".") + "."
		sum.About = []string{
			"Observers are receive-only stations that listen to the MeshCore mesh " + where + " and report every packet they hear to Ridgeline. They never transmit, so they add no load to the mesh. Their combined view is what the maps, the live feed and the analytics are built from.",
			"Each observer's page shows what it hears: packet rates, signal strength, its RF neighbours and its clock accuracy. More observers in more places mean fewer blind spots; anyone with a spare radio can run one.",
		}
		sum.ListTitle = "Observer stations"
		for i, o := range f.observers {
			if i == pageSummaryListMax {
				break
			}
			name := cleanShareText(o.Name, 60)
			if name == "" {
				continue
			}
			if a := areaName(o.Region); a != "" {
				name += " — " + a
			}
			sum.List = append(sum.List, name)
		}
	default:
		return nil
	}
	return sum
}

// pageSummaryAPI serves GET /api/page-summary?path=/nodes for the app's
// client-side navigations (a first load gets it in the shell).
func (s *Server) pageSummaryAPI(w http.ResponseWriter, r *http.Request) {
	sum := s.pageSummaryFor(r.URL.Query().Get("path"))
	if sum == nil {
		writeErr(w, http.StatusNotFound, "no summary for this page")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, sum)
}
