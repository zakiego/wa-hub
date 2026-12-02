// Package seed builds a demo inbox from synthetic whatsmeow payloads, for the
// dashboard in development and for break-ui. Ported from scripts/seed-demo.ts.
// No production data: every number is in the 62800000xxxx test range and
// every name is made up.
//
// Media rows are marked stored under media/<account>/ keys, and a photo and a
// short tone go into the local object store next to the file
// (<dir>/media-store) so the chat view can show them. Both are always local,
// never Lumbung.
package seed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/store"
	"github.com/zakiego/wa-hub/internal/watest"
)

// Options says what to seed and where.
type Options struct {
	Account accounts.Account
	// Path is the database file. It is deleted first, with its -wal and -shm.
	Path string
	// Worst adds the worst cases: a 2,000 message thread, voice notes only,
	// Chinese names, no name at all, very long text.
	Worst bool
	// Now is the clock in epoch ms.
	Now func() int64
}

// Counts is what a seeded database holds.
type Counts struct {
	Chats, Messages int64
	// Objects is the label of the local object store.
	Objects string
}

type person struct{ pn, lid string }

type seeder struct {
	ctx   context.Context
	st    *store.Store
	d     db.DB
	now   int64
	nowS  int64
	n     int
	err   error
	accID string
}

func (s *seeder) person() person {
	s.n++
	return person{pn: fmt.Sprintf("628000000%04d", s.n), lid: fmt.Sprintf("1900000000%05d", s.n)}
}

// ago is minutes before now, in seconds, as WhatsApp gives a timestamp.
func (s *seeder) ago(minutes int64) int64 { return s.nowS - minutes*60 }

func dm(p person, fromMe bool) watest.Key {
	return watest.Key{Chat: p.pn + "@s.whatsapp.net", FromMe: fromMe}
}

func dmLIDOnly(p person, fromMe bool) watest.Key {
	return watest.Key{Chat: p.lid + "@lid", FromMe: fromMe}
}

func (s *seeder) ingest(kind string, v any) {
	if s.err != nil {
		return
	}
	b, err := event.Encode(v)
	if err != nil {
		s.err = err
		return
	}
	if _, err := s.st.Ingest(s.ctx, kind, b, s.now); err != nil {
		s.err = fmt.Errorf("seed %s: %w", kind, err)
	}
}

func (s *seeder) messages(msgs ...watest.Msg) {
	for _, m := range msgs {
		if s.err != nil {
			return
		}
		b, err := event.NewMessage(m.Info, m.Message)
		if err != nil {
			s.err = err
			return
		}
		if _, err := s.st.Ingest(s.ctx, event.KindMessage, b, s.now); err != nil {
			s.err = fmt.Errorf("seed message: %w", err)
		}
	}
}

func (s *seeder) history(msgs []watest.Msg, progress uint32) {
	if s.err != nil {
		return
	}
	parts, err := event.NewHistory(watest.History(msgs, watest.HistoryOpts{Progress: proto.Uint32(progress)}))
	if err != nil {
		s.err = err
		return
	}
	for _, p := range parts {
		if _, err := s.st.Ingest(s.ctx, event.KindHistory, p, s.now); err != nil {
			s.err = fmt.Errorf("seed history: %w", err)
			return
		}
	}
}

type line struct {
	minutes int64
	me      bool
	body    string
}

func (s *seeder) say(p person, name string, lines ...line) {
	for _, l := range lines {
		s.messages(watest.TextFrom(dm(p, l.me), l.body, s.ago(l.minutes), name))
	}
}

func (s *seeder) run(q string, args ...any) {
	if s.err != nil {
		return
	}
	if _, err := s.d.Run(s.ctx, q, args...); err != nil {
		s.err = err
	}
}

// Run seeds a fresh database at o.Path.
func Run(ctx context.Context, o Options) (Counts, error) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(o.Path + suffix); err != nil && !os.IsNotExist(err) {
			return Counts{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(o.Path), 0o755); err != nil {
		return Counts{}, err
	}
	a := o.Account
	d, err := db.Open(ctx, db.FileConfig(o.Path), a.ID, a.Label)
	if err != nil {
		return Counts{}, err
	}
	defer d.Close()
	now := o.Now()
	s := &seeder{ctx: ctx, st: store.New(d, a.Policy.Groups, a.Policy.Media).SkipKinds(a.Policy.Skip), d: d, now: now, nowS: now / 1000, n: 200, accID: a.ID}

	// Waiting, oldest first in the queue.
	pa := s.person()
	s.say(pa, "Hj. Rahmah",
		line{60 * 26, false, "Assalamualaikum, rumah di Jl. A. Yani km 7 yang 2 lantai masih ada?"},
		line{60*26 - 3, false, "Kalau masih, boleh minta foto bagian dapur"},
	)
	s.ingest(event.KindContact, event.Contact{JID: pa.pn + "@s.whatsapp.net", FullName: "Bu Rahmah (Kayutangi)"})

	pb := s.person()
	s.say(pb, "Andi Saputra",
		line{60 * 30, true, "Selamat siang Pak Andi, ini brosur perumahan Citra Landasan"},
		line{60*3 + 12, false, "Siang. Tanah yang di Liang Anggang SHM atau masih SKT?"},
		line{60*3 + 10, false, "Terus bisa KPR?"},
		line{60*3 + 9, false, "Saya rencana survei hari Sabtu"},
	)

	pc := s.person()
	s.messages(watest.Image(dm(pc, false), "Ini lokasi kebun sawit yang saya tawarkan, 12 ha", s.ago(95)))
	s.messages(watest.TextFrom(dm(pc, false), "Harga 1,2 M nego", s.ago(94), "Pak Gusti"))

	pd := s.person()
	s.messages(watest.Voice(dm(pd, false), s.ago(40)), watest.Voice(dm(pd, false), s.ago(38)))

	// A LID-only chat, no phone number known yet.
	pe := s.person()
	s.messages(watest.TextFrom(dmLIDOnly(pe, false), "Halo kak, ruko di Banjarbaru disewakan per tahun berapa?", s.ago(25), "Nadia"))

	// Answered chats, with an edit, a revoke and reactions.
	pf := s.person()
	fReply := watest.TextFrom(dm(pf, true), "Rp 405 jt, Bu. Sudah termasuk pagar", s.ago(60*5-20), "")
	s.messages(
		watest.TextFrom(dm(pf, false), "Harga rumah type 45 di Gambut berapa ya?", s.ago(60*5), "Rina"),
		fReply,
	)
	s.messages(watest.Edit(dm(pf, true), fReply.Info.ID, "Rp 450 jt, Bu. Sudah termasuk pagar dan kanopi", s.ago(60*5-22)))
	s.messages(watest.Reaction(dm(pf, false), fReply.Info.ID, "🙏", s.ago(60*5-25)))
	fOops := watest.TextFrom(dm(pf, false), "Nomor rekening saya 1234xxxx (salah kirim)", s.ago(60*4), "Rina")
	s.messages(fOops)
	s.messages(watest.Revoke(dm(pf, false), fOops.Info.ID, s.ago(60*4-1)))
	s.messages(watest.TextFrom(dm(pf, true), "Baik Bu, kami tunggu kabarnya", s.ago(60*3), ""))

	pg := s.person()
	s.say(pg, "Pak Hendra", line{60 * 48, false, "Ok makasih infonya"})
	s.run("UPDATE chats SET state = 'done', state_at = ? WHERE wa_id = ?", now-3600_000, pg.pn)

	ph := s.person()
	s.say(ph, "Yusuf", line{60 * 8, false, "Minta pricelist kavling Sungai Tabuk"})
	s.run("UPDATE chats SET state = 'snoozed', state_at = ?, snoozed_until = ? WHERE wa_id = ?", now-600_000, now+16*3600_000, ph.pn)

	// A group: stored, searchable, never waiting.
	grp := "120363000000000777@g.us"
	s.ingest(event.KindGroup, event.Group{JID: grp, Subject: "Info Properti Banjarbaru"})
	s.messages(
		watest.TextFrom(watest.Key{Chat: grp, Participant: pb.pn + "@s.whatsapp.net"}, "Ada yang jual tanah dekat bandara?", s.ago(70), "Andi Saputra"),
		watest.TextFrom(watest.Key{Chat: grp, FromMe: true}, "Ada, Pak. Japri ya", s.ago(65), ""),
	)

	// History from last month, for the stats page.
	for day := int64(2); day <= 28; day += 2 {
		p := s.person()
		start := 60*24*day + 60*2
		s.history([]watest.Msg{
			watest.TextFrom(dm(p, false), "Permisi, mau tanya listing rumah", s.ago(start), fmt.Sprintf("Calon pembeli %d", day)),
			watest.TextFrom(dm(p, true), "Silakan, Pak/Bu", s.ago(start-15-day*3), ""),
		}, 50)
	}

	if o.Worst {
		s.worst()
	}
	// After the worst cases too, since a history chunk moves the sync state.
	if s.err == nil {
		s.err = s.st.HistoryComplete(ctx, now)
	}

	objectStore := objects.NewLocal(filepath.Join(filepath.Dir(o.Path), "media-store"))
	s.media(objectStore)
	s.avatars(objectStore)

	if s.err == nil {
		s.err = s.st.SetMe(ctx, "6280000000001@s.whatsapp.net", "190000000000001@lid")
	}
	if s.err == nil {
		s.err = s.st.SetSocket(ctx, "open", nil, now-3*3600_000)
	}
	if s.err == nil {
		s.err = s.st.Heartbeat(ctx, now-4*60_000)
	}
	if s.err != nil {
		return Counts{}, s.err
	}
	row, err := d.Get(ctx, "SELECT (SELECT count(*) FROM chats) AS chats, (SELECT count(*) FROM messages) AS messages")
	if err != nil {
		return Counts{}, err
	}
	return Counts{Chats: db.Int(row, "chats"), Messages: db.Int(row, "messages"), Objects: objectStore.Label()}, nil
}

func (s *seeder) worst() {
	// No name anywhere, and a number only.
	p1 := s.person()
	s.messages(watest.TextFrom(dm(p1, false), "?", s.ago(3), ""))

	// Chinese names and text.
	p2 := s.person()
	s.say(p2, "陈伟明 (Chen Weiming)", line{12, false, "你好，我想了解一下马辰的商业用地，价格大概多少？"})
	s.ingest(event.KindContact, event.Contact{JID: p2.pn + "@s.whatsapp.net", FullName: "陈伟明 · 投资人 · 雅加达介绍 · 第二次联系"})

	// Very long everything.
	p3 := s.person()
	s.say(p3, "Muhammad Rizky Ananda Pratama Syahputra bin Haji Abdurrahman Al-Banjari",
		line{7, false, strings.Repeat("Tolong kirimkan semua detail sertifikat, IMB, PBB lima tahun terakhir, ", 12) + "terima kasih."},
		line{6, false, strings.Repeat("https://www.example.com/sangat/panjang/sekali/tanpa/spasi/", 4) + "akhir"},
	)

	// Voice notes only, many of them.
	p4 := s.person()
	for i := int64(0); i < 9; i++ {
		s.messages(watest.Voice(dm(p4, false), s.ago(200-i*3)))
	}

	// A 2,000 message thread.
	p5 := s.person()
	batch := make([]watest.Msg, 0, 2000)
	for i := 0; i < 2000; i++ {
		me := i%3 == 2
		body := fmt.Sprintf("Pesan nomor %d: %s", i, strings.Repeat("tanya lagi soal harga ", 1+i%4))
		name := "Pak Panjang"
		if me {
			body, name = fmt.Sprintf("Balasan nomor %d", i), ""
		}
		batch = append(batch, watest.TextFrom(dm(p5, me), body, s.ago(int64(60*24*20-i*10)), name))
	}
	s.history(batch, 100)
	s.messages(watest.TextFrom(dm(p5, false), "Jadi bagaimana, Pak? Sudah 2000 pesan ini", s.ago(1), "Pak Panjang"))
}

// media marks media rows stored under keys shaped like real ones, and puts a
// file at each key so the chat view has something to load. The photo is a
// made-up 1280x720 landscape.
func (s *seeder) media(o objects.Store) {
	imageKey := fmt.Sprintf("media/%s/2026/11/%s", s.accID, strings.Repeat("a", 64))
	audioKey := fmt.Sprintf("media/%s/2026/11/%s", s.accID, strings.Repeat("b", 64))
	s.run(`UPDATE media SET status = 'stored', object_key = CASE kind WHEN 'audio' THEN ? ELSE ? END,
     mime = CASE kind WHEN 'audio' THEN 'audio/wav' ELSE mime END,
     width = CASE kind WHEN 'audio' THEN width ELSE 1280 END, height = CASE kind WHEN 'audio' THEN height ELSE 720 END,
     seconds = CASE kind WHEN 'audio' THEN 3 ELSE seconds END, source = NULL, fetched_at = ?`,
		audioKey, imageKey, s.now)
	// One failed download, so the status page has something to report.
	s.run("UPDATE media SET status = 'failed', object_key = NULL, error = 'HTTP 500 from the CDN, 6 attempts' WHERE id = (SELECT max(id) FROM media WHERE kind = 'audio')")
	if s.err != nil {
		return
	}
	pic, err := Picture(3, 1280, 720)
	if err != nil {
		s.err = err
		return
	}
	if err := o.Put(s.ctx, imageKey, pic, "image/png"); err != nil {
		s.err = err
		return
	}
	s.err = o.Put(s.ctx, audioKey, Tone(3), "audio/wav")
}

// avatars gives every other chat a made-up 96 px picture (a gradient and a
// sun, never a face); a few are known to have none, the rest were never
// asked. One key has no object behind it, so the UI's fallback shows too.
func (s *seeder) avatars(o objects.Store) {
	if s.err != nil {
		return
	}
	rows, err := s.d.All(s.ctx, "SELECT id FROM chats ORDER BY last_message_at DESC")
	if err != nil {
		s.err = err
		return
	}
	week := int64(7 * 86_400_000)
	for i, r := range rows {
		id := db.Int(r, "id")
		switch {
		case i%2 == 0:
			sum := sha256.Sum256([]byte(fmt.Sprintf("demo-avatar-%d", i)))
			key := objects.AvatarKey(s.accID, hex.EncodeToString(sum[:]))
			if i != 6 {
				pic, err := Picture(i, 96, 96)
				if err != nil {
					s.err = err
					return
				}
				if err := o.Put(s.ctx, key, pic, "image/png"); err != nil {
					s.err = err
					return
				}
			}
			s.run("UPDATE chats SET avatar_key = ?, avatar_at = ?, avatar_next_at = ? WHERE id = ?", key, s.now, s.now+week, id)
		case i%5 == 1:
			s.run("UPDATE chats SET avatar_at = ?, avatar_next_at = ? WHERE id = ?", s.now, s.now+week, id)
		}
	}
}

// Picture is a PNG: a diagonal gradient in hue seed, with a pale sun.
func Picture(seed, width, height int) ([]byte, error) {
	scale := float64(height) / 96
	hue := float64((seed * 47) % 360)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			sun := math.Hypot(float64(x)-float64(width)*2/3, float64(y)-34*scale) < 16*scale
			var c color.RGBA
			if sun {
				c = hsl(hue, 0.6, 0.9)
			} else {
				c = hsl(math.Mod(hue+float64(x+y)/(4*scale), 360), 0.45, 0.35+float64(y)/float64(height)*0.25)
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func hsl(h, s, l float64) color.RGBA {
	k := func(n float64) float64 { return math.Mod(n+h/30, 12) }
	a := s * math.Min(l, 1-l)
	f := func(n float64) uint8 {
		v := l - a*math.Max(-1, math.Min(math.Min(k(n)-3, 9-k(n)), 1))
		return uint8(math.Round(v * 255))
	}
	return color.RGBA{R: f(0), G: f(8), B: f(4), A: 255}
}

// Tone is a quiet two-note chime as 16-bit mono WAV: something a voice note
// player can load and seek in.
func Tone(seconds int) []byte {
	const rate = 16_000
	n := rate * seconds
	buf := make([]byte, 44+n*2)
	copy(buf[0:], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(36+n*2))
	copy(buf[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	binary.LittleEndian.PutUint16(buf[20:], 1)
	binary.LittleEndian.PutUint16(buf[22:], 1)
	binary.LittleEndian.PutUint32(buf[24:], rate)
	binary.LittleEndian.PutUint32(buf[28:], rate*2)
	binary.LittleEndian.PutUint16(buf[32:], 2)
	binary.LittleEndian.PutUint16(buf[34:], 16)
	copy(buf[36:], "data")
	binary.LittleEndian.PutUint32(buf[40:], uint32(n*2))
	for i := 0; i < n; i++ {
		t := float64(i) / rate
		f := 880.0
		if math.Mod(t, 1) < 0.5 {
			f = 660
		}
		fade := math.Min(1, math.Min(math.Mod(t, 0.5)*20, (0.5-math.Mod(t, 0.5))*20))
		v := int16(math.Round(math.Sin(2*math.Pi*f*t) * 6000 * fade))
		binary.LittleEndian.PutUint16(buf[44+i*2:], uint16(v))
	}
	return buf
}
