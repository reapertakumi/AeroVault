// Package video changes videos with ffmpeg: it makes copies a browser can
// play (iPhones record HEVC, which many browsers can't show), trims, and
// draws captions into them.
//
// The Pi has no spare power for this, so one job runs at a time, on two
// cores and at a low priority. Without an ffmpeg everything else in
// AeroVault works as before.
package video

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	playEdge    = 1600                // the longest side of a copy made for playing: 1080p iPhone videos stay near 100 MB of memory
	keepFor     = 60 * 24 * time.Hour // a copy nobody watched for this long goes
	keepBytes   = 10 << 30            // and the oldest go when they take more than this together
	jobTimeout  = 6 * time.Hour
	staleAfter  = 25 * time.Second // a waiting copy nobody asks for any more is not made
	forgetAfter = time.Hour        // finished jobs are remembered this long
	maxWaiting  = 20               // jobs per user
	formats     = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,ogg,mpegts"
)

var (
	ErrNoFFmpeg = errors.New("this server has no ffmpeg, so it can't change videos")
	ErrMemory   = errors.New("the server ran out of memory for this video: give the container more (mem_limit in docker-compose.yml, 512m is enough)")
	ErrUnread   = errors.New("this video can't be read")
	ErrBusy     = errors.New("too many videos are waiting already")
	ErrNoJob    = errors.New("no such job")
	ErrLater    = errors.New("a big video is being converted: ask again later")
)

// Service runs ffmpeg and keeps the copies made for playing.
type Service struct {
	bin string // "" without ffmpeg
	dir string // the copies: <dir>/<user>/<key>.mp4
	tmp string // edited videos until they are put in place

	run    chan struct{} // one long job at a time
	poster chan struct{} // and one still picture
	pixels atomic.Int64  // of the video being encoded, 0: none is
	share  float64       // percent of a CPU core a long job may use, 0: no limit

	mu   sync.Mutex
	jobs map[string]*job
	info map[string]Info // by key
}

// New looks for ffmpeg in $AV_FFMPEG, at /ffmpeg (the Docker image) and in
// the PATH. tmp must be on the disk the users' files are on.
func New(dir, tmp string) *Service {
	s := &Service{dir: dir, tmp: tmp, run: make(chan struct{}, 1), poster: make(chan struct{}, 1), share: cpuShare(),
		jobs: map[string]*job{}, info: map[string]Info{}}
	want := os.Getenv("AV_FFMPEG")
	if want == "off" {
		return s
	}
	for _, p := range []string{want, "/ffmpeg", "ffmpeg"} {
		if p == "" {
			continue
		}
		if abs, err := exec.LookPath(p); err == nil {
			s.bin = abs
			break
		}
	}
	return s
}

// OK tells whether there is an ffmpeg.
func (s *Service) OK() bool { return s != nil && s.bin != "" }

// Info is what the editor and the converter need to know of a video.
type Info struct {
	Duration float64 `json:"duration"` // seconds
	W        int     `json:"w"`        // as it is shown (turned)
	H        int     `json:"h"`
	Codec    string  `json:"codec"`
	Audio    string  `json:"audio,omitempty"` // its codec, "" without sound
}

var (
	reDuration = regexp.MustCompile(`Duration: (\d+):(\d\d):(\d\d(?:\.\d+)?)`)
	reVideo    = regexp.MustCompile(`Stream #0:\d+.*?: Video: (\w+).*?, (\d{2,5})x(\d{2,5})`)
	reAudio    = regexp.MustCompile(`Stream #0:\d+.*?: Audio: (\w+)`)
	reTurn     = regexp.MustCompile(`rotation of (-?\d+)`)
)

func parseInfo(out string) (Info, error) {
	var i Info
	// a cover picture is listed as a video too: skip those
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if !strings.Contains(l, "(attached pic)") {
			lines = append(lines, l)
		}
	}
	out = strings.Join(lines, "\n")
	v := reVideo.FindStringSubmatchIndex(out)
	if v == nil {
		return i, ErrUnread
	}
	i.Codec = out[v[2]:v[3]]
	i.W, _ = strconv.Atoi(out[v[4]:v[5]])
	i.H, _ = strconv.Atoi(out[v[6]:v[7]])
	rest := out[v[1]:]
	if n := strings.Index(rest, "Stream #0:"); n >= 0 {
		rest = rest[:n]
	}
	if m := reTurn.FindStringSubmatch(rest); m != nil {
		if deg, _ := strconv.Atoi(m[1]); deg%180 != 0 {
			i.W, i.H = i.H, i.W
		}
	}
	if m := reDuration.FindStringSubmatch(out); m != nil {
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		sec, _ := strconv.ParseFloat(m[3], 64)
		i.Duration = float64(h*3600+min*60) + sec
	}
	if m := reAudio.FindStringSubmatch(out); m != nil {
		i.Audio = m[1]
	}
	return i, nil
}

// Probe reads what kind of video a file is.
func (s *Service) Probe(ctx context.Context, abs string) (Info, error) {
	if !s.OK() {
		return Info{}, ErrNoFFmpeg
	}
	key, err := contentKey(abs)
	if err != nil {
		return Info{}, err
	}
	s.mu.Lock()
	i, ok := s.info[key]
	s.mu.Unlock()
	if ok {
		return i, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// without an output it stops after printing what it found, with an error
	out, _ := exec.CommandContext(ctx, s.bin, "-hide_banner", "-nostdin", "-format_whitelist", formats, "-i", "file:"+abs).CombinedOutput()
	if i, err = parseInfo(string(out)); err != nil {
		return i, err
	}
	s.mu.Lock()
	if len(s.info) > 5000 {
		clear(s.info)
	}
	s.info[key] = i
	s.mu.Unlock()
	return i, nil
}

// contentKey names a video by its size and both of its ends, so its copy is
// found again after it was renamed or moved.
func contentKey(abs string) (string, error) {
	f, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	const part = 64 << 10
	h := sha1.New()
	fmt.Fprintf(h, "%d\x00", fi.Size())
	if _, err := io.CopyN(h, f, part); err != nil && err != io.EOF {
		return "", err
	}
	if fi.Size() > part {
		if _, err := f.Seek(max(part, fi.Size()-part), io.SeekStart); err != nil {
			return "", err
		}
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ---- jobs ----

type job struct {
	id, key  string
	user     int64
	state    string // waiting, working, done, failed
	progress float64
	err      string
	result   any
	seen     time.Time // someone asked for it
	ended    time.Time
	cancel   context.CancelFunc
}

// Status is what the page is told about a job.
type Status struct {
	ID       string  `json:"id,omitempty"`
	State    string  `json:"state"` // ready, waiting, working, done, failed
	Progress float64 `json:"progress"`
	Error    string  `json:"error,omitempty"`
	Result   any     `json:"result,omitempty"`
}

func (j *job) status() Status {
	return Status{ID: j.id, State: j.state, Progress: j.progress, Error: j.err, Result: j.result}
}

// start queues work; key makes a second request for the same thing join the
// first. A stale job (nobody asked for it lately) is dropped when its turn
// comes, if it may be.
func (s *Service) start(user int64, key string, dropStale bool, work func(ctx context.Context, progress func(float64)) (any, error)) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	waiting := 0
	for id, j := range s.jobs {
		if !j.ended.IsZero() && now.Sub(j.ended) > forgetAfter {
			delete(s.jobs, id)
			continue
		}
		if j.ended.IsZero() && j.user == user {
			if j.key == key {
				j.seen = now
				return j.status(), nil
			}
			waiting++
		}
	}
	if waiting >= maxWaiting {
		return Status{}, ErrBusy
	}
	b := make([]byte, 8)
	rand.Read(b)
	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	j := &job{id: hex.EncodeToString(b), key: key, user: user, state: "waiting", seen: now, cancel: cancel}
	s.jobs[j.id] = j
	go func() {
		defer cancel()
		end := func(state, msg string, res any) {
			s.mu.Lock()
			j.state, j.err, j.result, j.ended = state, msg, res, time.Now()
			s.mu.Unlock()
		}
		select {
		case s.run <- struct{}{}:
			defer func() { <-s.run }()
		case <-ctx.Done():
			end("failed", "stopped", nil)
			return
		}
		s.mu.Lock()
		stale := dropStale && time.Since(j.seen) > staleAfter
		if !stale {
			j.state = "working"
		}
		s.mu.Unlock()
		if stale {
			end("failed", "nobody was waiting for it any more", nil)
			return
		}
		res, err := work(ctx, func(p float64) {
			s.mu.Lock()
			j.progress = min(1, max(j.progress, p))
			s.mu.Unlock()
		})
		switch {
		case ctx.Err() != nil:
			end("failed", "stopped", nil)
		case err != nil:
			end("failed", err.Error(), nil)
		default:
			end("done", "", res)
		}
	}()
	return j.status(), nil
}

// Job tells how a user's job is doing.
func (s *Service) Job(user int64, id string) (Status, error) {
	if s == nil {
		return Status{}, ErrNoJob
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok || j.user != user {
		return Status{}, ErrNoJob
	}
	j.seen = time.Now()
	return j.status(), nil
}

// Cancel stops a user's job.
func (s *Service) Cancel(user int64, id string) error {
	if s == nil {
		return ErrNoJob
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok || j.user != user {
		return ErrNoJob
	}
	j.cancel()
	return nil
}

// ---- ffmpeg ----

// Reading a video of more pixels than this takes so much memory that nothing
// else is read next to it (4K; not 1080p).
const bigPixels = 2_500_000

// encoding says that a video is being encoded from now on, waits for a still
// picture that is being taken, and returns what to call at the end.
func (s *Service) encoding(i Info) func() {
	s.pixels.Store(int64(i.W * i.H))
	s.poster <- struct{}{}
	<-s.poster
	return func() { s.pixels.Store(0) }
}

// exec runs ffmpeg with args and reports how far it is, of total seconds.
// When the system stopped it for want of memory (someone signed in or opened
// big photos just then) it tries again.
func (s *Service) exec(ctx context.Context, total float64, progress func(float64), args ...string) error {
	for try := 1; ; try++ {
		err := s.execOnce(ctx, total, progress, args...)
		if err != ErrMemory || try == 3 {
			return err
		}
		log.Printf("video: ffmpeg was stopped because memory ran out, trying again")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryAfter):
		}
	}
}

var retryAfter = 5 * time.Second

func (s *Service) execOnce(ctx context.Context, total float64, progress func(float64), args ...string) error {
	args = append([]string{"-hide_banner", "-nostdin", "-y", "-loglevel", "error", "-progress", "pipe:1", "-nostats"}, args...)
	cmd := exec.CommandContext(ctx, s.bin, args...)
	cmd.WaitDelay = 5 * time.Second
	var errOut tail
	cmd.Stderr = &errOut
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stepAside(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	started(cmd.Process.Pid)
	over := make(chan struct{})
	held := make(chan struct{})
	go func() {
		defer close(held)
		hold(cmd.Process.Pid, s.share, over)
	}()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok && total > 0 && progress != nil {
			if us, err := strconv.ParseFloat(v, 64); err == nil && us > 0 {
				progress(us / 1e6 / total)
			}
		}
	}
	close(over) // before Wait: until then the process id is still its own
	<-held
	err = cmd.Wait()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if killed(err) {
		return ErrMemory
	}
	msg := strings.TrimSpace(errOut.String())
	log.Printf("ffmpeg: %v: %s", err, msg)
	switch {
	case strings.Contains(msg, "No space left"):
		return errors.New("the disk is full")
	case strings.Contains(msg, "Cannot allocate memory"):
		return ErrMemory
	case strings.Contains(msg, "Decoder not found"), strings.Contains(msg, "no decoder"), strings.Contains(msg, "none (codec"):
		return errors.New("this kind of video can't be changed here")
	}
	return ErrUnread
}

// tail keeps the end of what ffmpeg complains about.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2000 {
		t.b = append([]byte(nil), t.b[len(t.b)-2000:]...)
	}
	return len(p), nil
}
func (t *tail) String() string { return string(t.b) }

// lean makes x264 keep as few pictures in memory as it can. The files get a
// little bigger for it, the picture stays as good.
var lean = []string{"-c:v", "libx264", "-preset", "superfast", "-threads", "1",
	"-x264-params", "rc-lookahead=0:sync-lookahead=0:bframes=0:ref=1:weightp=0:subme=0"}

// cpuShare is how much of one CPU core converting may use, in percent
// (AV_VIDEO_CPU, 0: no limit).
func cpuShare() float64 {
	if v, err := strconv.Atoi(os.Getenv("AV_VIDEO_CPU")); err == nil && v >= 0 {
		return float64(v)
	}
	return 80
}

// OutSize is how big a video comes out with its longest side at most edge
// (0: as it is). H.264 wants even numbers.
func (i Info) OutSize(edge int) (w, h int) {
	w, h = i.W, i.H
	if long := max(w, h); edge > 0 && long > edge {
		w, h = (w*edge+long/2)/long, (h*edge+long/2)/long
	}
	return max(2, w/2*2), max(2, h/2*2)
}

// ---- copies for playing ----

func (s *Service) playPath(user int64, abs string) (string, string, error) {
	key, err := contentKey(abs)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(s.dir, strconv.FormatInt(user, 10), key+".mp4"), key, nil
}

// Ready returns the copy made for playing, if there is one.
func (s *Service) Ready(user int64, abs string) (string, bool) {
	if s == nil {
		return "", false
	}
	p, _, err := s.playPath(user, abs)
	if err != nil {
		return "", false
	}
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	now := time.Now()
	os.Chtimes(p, now, now) // so it is kept
	return p, true
}

// Play makes a copy every browser plays (H.264, up to 1600 pixels wide or high), or tells how
// far it is. State is "ready" when it is there.
func (s *Service) Play(user int64, abs string) (Status, error) {
	if !s.OK() {
		return Status{}, ErrNoFFmpeg
	}
	out, key, err := s.playPath(user, abs)
	if err != nil {
		return Status{}, err
	}
	if _, err := os.Stat(out); err == nil {
		return Status{State: "ready", Progress: 1}, nil
	}
	return s.start(user, "play:"+key, true, func(ctx context.Context, progress func(float64)) (any, error) {
		i, err := s.Probe(ctx, abs)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
			return nil, err
		}
		defer s.encoding(i)()
		w, h := i.OutSize(playEdge)
		tmp := out + ".part"
		defer os.Remove(tmp)
		began := time.Now()
		err = s.exec(ctx, i.Duration, progress, append(append([]string{"-threads", "1", "-format_whitelist", formats, "-i", "file:" + abs,
			"-map", "0:v:0", "-map", "0:a:0?", "-sn", "-dn",
			"-filter_threads", "1", "-vf", fmt.Sprintf("scale=%d:%d:flags=bilinear,setsar=1,format=yuv420p", w, h), "-fpsmax", "30",
			"-c:a", "aac", "-b:a", "128k", "-ac", "2", "-crf", "23"}, lean...),
			"-movflags", "+faststart", "-f", "mp4", "file:"+tmp)...)
		if err != nil {
			return nil, err
		}
		log.Printf("video: made a copy to play of a %s video of %.0f s in %s", i.Codec, i.Duration, time.Since(began).Round(time.Second))
		return nil, os.Rename(tmp, out)
	})
}

// ---- editing ----

// Caption is a picture laid over the video for a while.
type Caption struct {
	PNG      []byte
	X, Y     int
	From, To float64 // seconds of the original video
}

// Edit cuts a video and draws captions into it.
type Edit struct {
	Src        string
	Start, End float64 // End 0: to the end
	Edge       int     // the longest side, when it has captions; 0: as it is
	Captions   []Caption
	MOV        bool // write a .mov, not an .mp4
}

// Edit makes the edited video in a temporary file and hands it to place,
// which moves it where it belongs. Without captions nothing is encoded
// again: it takes a moment and the quality stays exactly the same.
func (s *Service) Edit(user int64, e Edit, place func(tmp string) (any, error)) (Status, error) {
	if !s.OK() {
		return Status{}, ErrNoFFmpeg
	}
	b := make([]byte, 8)
	rand.Read(b)
	name := "video-" + hex.EncodeToString(b)
	return s.start(user, name, false, func(ctx context.Context, progress func(float64)) (any, error) {
		i, err := s.Probe(ctx, e.Src)
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(s.tmp, name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		end := e.End
		if end <= 0 || (i.Duration > 0 && end > i.Duration) {
			end = i.Duration
		}
		if end-e.Start < 0.1 {
			return nil, errors.New("nothing is left of the video")
		}
		out := filepath.Join(dir, "out")
		var args []string
		if e.Start > 0 {
			args = append(args, "-ss", sec(e.Start))
		}
		args = append(args, "-threads", "1", "-format_whitelist", formats, "-i", "file:"+e.Src)
		if len(e.Captions) == 0 {
			args = append(args, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy")
			if i.Codec == "hevc" {
				args = append(args, "-tag:v", "hvc1") // Safari wants it
			}
		} else {
			defer s.encoding(i)()
			w, h := i.OutSize(e.Edge)
			g := fmt.Sprintf("[0:v:0]scale=%d:%d:flags=bicubic,setsar=1,format=yuv420p[v0]", w, h)
			for n, c := range e.Captions {
				p := filepath.Join(dir, fmt.Sprintf("%d.rgba", n))
				size, err := writeRaw(p, c.PNG)
				if err != nil {
					return nil, err
				}
				args = append(args, "-f", "rawvideo", "-pixel_format", "rgba", "-video_size", size, "-i", "file:"+p)
				g += fmt.Sprintf(";[v%d][%d:v]overlay=%d:%d:enable='between(t,%s,%s)'[v%d]", n, n+1, c.X, c.Y,
					sec(max(0, c.From-e.Start)), sec(c.To-e.Start), n+1)
			}
			args = append(args, "-filter_complex", g, "-map", fmt.Sprintf("[v%d]", len(e.Captions)), "-map", "0:a:0?",
				"-filter_complex_threads", "1", "-fpsmax", "60", "-crf", "19", "-pix_fmt", "yuv420p")
			args = append(args, lean...)
			if i.Audio == "aac" && e.Start == 0 {
				args = append(args, "-c:a", "copy")
			} else {
				args = append(args, "-c:a", "aac", "-b:a", "192k", "-ac", "2")
			}
		}
		format := "mp4"
		if e.MOV {
			format = "mov"
		}
		args = append(args, "-t", sec(end-e.Start), "-map_metadata", "0", "-movflags", "+faststart+use_metadata_tags", "-f", format, "file:"+out)
		if err := s.exec(ctx, end-e.Start, progress, args...); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return place(out)
	})
}

// writeRaw unpacks a PNG for ffmpeg, whose small build can't read them.
func writeRaw(p string, b []byte) (size string, err error) {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	r := img.Bounds()
	raw, ok := img.(*image.NRGBA)
	if !ok || raw.Stride != r.Dx()*4 {
		raw = image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		draw.Draw(raw, raw.Bounds(), img, r.Min, draw.Src)
	}
	return fmt.Sprintf("%dx%d", r.Dx(), r.Dy()), os.WriteFile(p, raw.Pix, 0o640)
}

func sec(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }

// Poster takes a still picture (JPEG, up to 640 px) from a video. It is
// ErrLater when that would need too much memory next to one being encoded.
func (s *Service) Poster(abs string) ([]byte, error) {
	if !s.OK() {
		return nil, ErrNoFFmpeg
	}
	s.poster <- struct{}{}
	defer func() { <-s.poster }()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	i, err := s.Probe(ctx, abs)
	if err != nil {
		return nil, err
	}
	if px := s.pixels.Load(); px > 0 && max(px, int64(i.W*i.H)) > bigPixels {
		return nil, ErrLater
	}
	cmd := exec.CommandContext(ctx, s.bin, "-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "1",
		"-ss", sec(min(1, i.Duration/3)), "-format_whitelist", formats, "-i", "file:"+abs, "-map", "0:v:0", "-frames:v", "1",
		"-vf", "scale=640:640:force_original_aspect_ratio=decrease,format=yuvj420p", "-q:v", "4", "-f", "mjpeg", "pipe:1")
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	stepAside(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	started(cmd.Process.Pid)
	if err := cmd.Wait(); err != nil || out.Len() == 0 {
		return nil, ErrUnread
	}
	return out.Bytes(), nil
}

// ---- cleaning ----

// Clean removes copies nobody watched for a long time, and the oldest ones
// when they take too much room.
func (s *Service) Clean(now time.Time) {
	type item struct {
		path string
		size int64
		at   time.Time
	}
	var all []item
	var total int64
	files, _ := filepath.Glob(filepath.Join(s.dir, "*", "*.mp4"))
	for _, p := range files {
		if fi, err := os.Stat(p); err == nil {
			all = append(all, item{p, fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
	}
	sort.Slice(all, func(a, b int) bool { return all[a].at.Before(all[b].at) })
	for _, it := range all {
		if now.Sub(it.at) <= keepFor && total <= keepBytes {
			break
		}
		if os.Remove(it.path) == nil {
			total -= it.size
		}
	}
	parts, _ := filepath.Glob(filepath.Join(s.dir, "*", "*.part")) // left by a crash
	for _, p := range parts {
		if fi, err := os.Stat(p); err == nil && now.Sub(fi.ModTime()) > jobTimeout {
			os.Remove(p)
		}
	}
}

// DeleteUser stops a user's jobs and drops their copies.
func (s *Service) DeleteUser(user int64) error {
	s.mu.Lock()
	for _, j := range s.jobs {
		if j.user == user {
			j.cancel()
		}
	}
	s.mu.Unlock()
	return os.RemoveAll(filepath.Join(s.dir, strconv.FormatInt(user, 10)))
}
