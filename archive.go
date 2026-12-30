package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"attic/deflate64"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
	"github.com/nwaples/rardecode/v2"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
	"golang.org/x/text/encoding/charmap"
)

// Entry is one file, folder or link inside a game, whether that game is an archive or a folder.
type Entry struct {
	Name string // slash separated, relative
	Size int64
	CRC  uint32 // 0 when the source has none
	Mode fs.FileMode
	Mod  time.Time
	Link string // tar and rar give the target here; zip and 7z keep it as the content
}

type walkFunc func(e Entry, open func() (io.ReadCloser, error)) error

var errEnough = errors.New("stop walking")

func init() {
	zip.RegisterDecompressor(9, deflate64.NewReader)
	zip.RegisterDecompressor(12, func(r io.Reader) io.ReadCloser { return io.NopCloser(bzip2.NewReader(r)) })
	zip.RegisterDecompressor(14, func(r io.Reader) io.ReadCloser { return lazyReader(func() (io.Reader, error) { return zipLZMA(r) }) })
	zip.RegisterDecompressor(93, func(r io.Reader) io.ReadCloser {
		return lazyReader(func() (io.Reader, error) { return zstd.NewReader(r) })
	})
	zip.RegisterDecompressor(95, func(r io.Reader) io.ReadCloser {
		return lazyReader(func() (io.Reader, error) { return xz.NewReader(r) })
	})
}

// zipLZMA rewrites the zip flavour of the LZMA header into the one the lzma package reads.
func zipLZMA(r io.Reader) (io.Reader, error) {
	h := make([]byte, 9)
	if _, err := io.ReadFull(r, h); err != nil {
		return nil, err
	}
	if h[2] != 5 || h[3] != 0 {
		return nil, errors.New("unknown LZMA header in zip")
	}
	head := append(h[4:9:9], 255, 255, 255, 255, 255, 255, 255, 255)
	return lzma.NewReader(io.MultiReader(strings.NewReader(string(head)), r))
}

type lazy struct {
	make func() (io.Reader, error)
	r    io.Reader
}

func lazyReader(f func() (io.Reader, error)) io.ReadCloser { return &lazy{make: f} }
func (l *lazy) Read(p []byte) (int, error) {
	if l.r == nil {
		r, err := l.make()
		if err != nil {
			return 0, err
		}
		l.r = r
	}
	return l.r.Read(p)
}
func (l *lazy) Close() error {
	if d, ok := l.r.(*zstd.Decoder); ok {
		d.Close()
	}
	return nil
}

func cleanName(s string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(s, `\`, "/")), "/")
}

// walkSource visits everything inside an archive or a folder, in stored order.
func walkSource(p string, fn walkFunc) error {
	st, err := os.Stat(p)
	if err != nil {
		return err
	}
	if st.IsDir() {
		err = walkFolder(p, fn)
	} else {
		switch archiveFormat(p) {
		case "zip":
			err = walkZip(p, fn)
		case "7z":
			err = walk7z(p, fn)
		case "rar":
			err = walkRar(p, fn)
		case "tar":
			err = walkTar(p, fn)
		default:
			err = fmt.Errorf("%s is not an archive Attic can read", filepath.Base(p))
		}
	}
	if errors.Is(err, errEnough) {
		return nil
	}
	return err
}

// listSource names everything inside a source while reading as little of it as possible.
// partial means it stopped early, which only happens to a tar: it has no index, so listing it means reading it.
func listSource(p string, limit time.Duration, fn func(Entry)) (partial bool, err error) {
	format := archiveFormat(p)
	if st, err := os.Stat(p); err != nil {
		return false, err
	} else if st.IsDir() {
		format = ""
	}
	each := func(e Entry, _ func() (io.ReadCloser, error)) error { fn(e); return nil }
	switch format {
	case "rar":
		return false, listRar(p, fn)
	case "tar":
		f, err := os.Open(p)
		if err != nil {
			return false, err
		}
		defer f.Close()
		end := time.Now().Add(limit)
		err = readTar(until{f, end}, p, each)
		if err != nil && time.Now().After(end) {
			return true, nil
		}
		return false, err
	}
	return false, walkSource(p, each)
}

// until reads from a file up to a moment in time.
type until struct {
	r   io.Reader
	end time.Time
}

func (u until) Read(p []byte) (int, error) {
	if time.Now().After(u.end) {
		return 0, errEnough
	}
	return u.r.Read(p)
}

// listRar reads only the headers. Next would unpack a solid archive to get from one file to the next.
func listRar(p string, fn func(Entry)) error {
	files, err := rardecode.List(p)
	if err != nil {
		return rarError(err)
	}
	for _, f := range files {
		if f.Encrypted {
			return errPassword
		}
		fn(rarEntry(&f.FileHeader))
	}
	return nil
}

func rarEntry(h *rardecode.FileHeader) Entry {
	e := Entry{Name: cleanName(h.Name), Size: h.UnPackedSize, Mode: h.Mode(), Mod: h.ModificationTime}
	if h.IsDir {
		e.Mode |= fs.ModeDir
	}
	if h.LinkType == rardecode.LinkTypeUnixSymlink || h.LinkType == rardecode.LinkTypeWindowsSymlink {
		e.Mode |= fs.ModeSymlink
		e.Link = h.LinkTarget
	}
	return e
}

func walkFolder(root string, fn walkFunc) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		e := Entry{Name: filepath.ToSlash(rel), Size: info.Size(), Mode: info.Mode(), Mod: info.ModTime()}
		if e.Mode&fs.ModeSymlink != 0 {
			if e.Link, err = os.Readlink(p); err != nil {
				return err
			}
		}
		return fn(e, func() (io.ReadCloser, error) { return os.Open(p) })
	})
}

func walkZip(p string, fn walkFunc) error {
	r, err := zip.OpenReader(p)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		name := f.Name
		if f.NonUTF8 {
			if s, err := charmap.CodePage437.NewDecoder().String(name); err == nil {
				name = s
			}
		}
		if f.Flags&1 != 0 {
			return errPassword
		}
		mode := f.Mode()
		if strings.HasSuffix(name, `\`) {
			mode |= fs.ModeDir
		}
		if err := fn(Entry{Name: cleanName(name), Size: int64(f.UncompressedSize64), CRC: f.CRC32, Mode: mode, Mod: f.Modified}, f.Open); err != nil {
			return err
		}
	}
	return nil
}

var errPassword = errors.New("this archive is password protected, which Attic can't open yet")

func walk7z(p string, fn walkFunc) error {
	r, err := sevenzip.OpenReader(p)
	if err != nil {
		var re *sevenzip.ReadError
		if errors.As(err, &re) && re.Encrypted {
			return errPassword
		}
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if err := fn(Entry{Name: cleanName(f.Name), Size: int64(f.UncompressedSize), CRC: f.CRC32, Mode: f.Mode(), Mod: f.Modified}, f.Open); err != nil {
			var re *sevenzip.ReadError
			if errors.As(err, &re) && re.Encrypted {
				return errPassword
			}
			return err
		}
	}
	return nil
}

func walkRar(p string, fn walkFunc) error {
	r, err := rardecode.OpenReader(p)
	if err != nil {
		return rarError(err)
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return rarError(err)
		}
		if h.Encrypted {
			return errPassword
		}
		if err := fn(rarEntry(h), func() (io.ReadCloser, error) { return io.NopCloser(r), nil }); err != nil {
			return rarError(err)
		}
	}
}

func rarError(err error) error {
	if errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
		return errPassword
	}
	return err
}

func walkTar(p string, fn walkFunc) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return readTar(f, p, fn)
}

func readTar(f io.Reader, p string, fn walkFunc) (err error) {
	var r io.Reader = bufio.NewReaderSize(f, 1<<20)
	switch l := strings.ToLower(p); {
	case strings.HasSuffix(l, "gz"):
		r, err = gzip.NewReader(r)
	case strings.HasSuffix(l, "bz2"):
		r = bzip2.NewReader(r)
	case strings.HasSuffix(l, "xz"):
		r, err = xz.NewReader(r)
	case strings.HasSuffix(l, "zst"):
		var z *zstd.Decoder
		if z, err = zstd.NewReader(r); err == nil {
			defer z.Close()
			r = z
		}
	}
	if err != nil {
		return err
	}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		e := Entry{Name: cleanName(h.Name), Size: h.Size, Mode: h.FileInfo().Mode(), Mod: h.ModTime, Link: h.Linkname}
		if h.Typeflag == tar.TypeLink {
			return errors.New("this tar contains hard links, which Attic can't unpack yet")
		}
		if err := fn(e, func() (io.ReadCloser, error) { return io.NopCloser(t), nil }); err != nil {
			return err
		}
	}
}

func archiveFormat(p string) string {
	l := strings.ToLower(filepath.Base(p))
	for _, x := range []struct{ suffix, format string }{
		{".zip", "zip"}, {".7z", "7z"}, {".7z.001", "7z"}, {".rar", "rar"},
		{".tar", "tar"}, {".tar.gz", "tar"}, {".tgz", "tar"}, {".tar.bz2", "tar"}, {".tar.xz", "tar"}, {".tar.zst", "tar"},
	} {
		if strings.HasSuffix(l, x.suffix) {
			return x.format
		}
	}
	return ""
}

// archiveSet is an archive with all its volumes.
type archiveSet struct {
	First   string // the file to open
	Base    string // name without extension or volume number
	Parts   []string
	Size    int64
	Mod     int64
	Missing string // set when a volume in the middle is absent
}

var (
	rePartRar = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.rar$`)
	reOldRar  = regexp.MustCompile(`(?i)^(.*)\.([r-z])(\d\d)$`)
	reSplit   = regexp.MustCompile(`(?i)^(.*)\.7z\.(\d{3})$`)
	reExt     = regexp.MustCompile(`(?i)\.(zip|7z|rar|tar|tgz|tar\.(gz|bz2|xz|zst))$`)
)

// groupArchives finds the archives among files, joining the volumes of split ones.
func groupArchives(files []fs.FileInfo) []archiveSet {
	type vol struct {
		n int
		f fs.FileInfo
	}
	sets := map[string][]vol{}
	for _, f := range files {
		n := f.Name()
		if m := rePartRar.FindStringSubmatch(n); m != nil {
			i, _ := strconv.Atoi(m[2])
			sets[m[1]+"|part"] = append(sets[m[1]+"|part"], vol{i, f})
		} else if m := reSplit.FindStringSubmatch(n); m != nil {
			i, _ := strconv.Atoi(m[2])
			sets[m[1]+"|7z"] = append(sets[m[1]+"|7z"], vol{i, f})
		} else if m := reOldRar.FindStringSubmatch(n); m != nil {
			i, _ := strconv.Atoi(m[3])
			i += 100*int(strings.ToLower(m[2])[0]-'r') + 2
			sets[m[1]+"|rar"] = append(sets[m[1]+"|rar"], vol{i, f})
		} else if m := reExt.FindStringSubmatchIndex(n); m != nil {
			k := n[:m[0]] + "|" + strings.ToLower(n[m[2]:m[3]])
			sets[k] = append(sets[k], vol{1, f})
		}
	}
	var out []archiveSet
	for k, v := range sets {
		sort.Slice(v, func(i, j int) bool { return v[i].n < v[j].n })
		if v[0].n != 1 && len(v) == 1 {
			continue // a stray file such as "game.x64", not a volume
		}
		s := archiveSet{First: v[0].f.Name(), Base: k[:strings.LastIndex(k, "|")]}
		for i, x := range v {
			s.Parts = append(s.Parts, x.f.Name())
			s.Size += x.f.Size()
			s.Mod = max(s.Mod, x.f.ModTime().Unix())
			if x.n != i+1 && s.Missing == "" {
				s.Missing = fmt.Sprintf("part %d of this archive is missing", i+1)
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].First < out[j].First })
	return out
}

// copyChecked copies one entry, returning its CRC, and fails when it differs from the recorded one.
func copyChecked(w io.Writer, e Entry, open func() (io.ReadCloser, error)) (uint32, error) {
	r, err := open()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	h := crc32.NewIEEE()
	b := bufio.NewWriterSize(struct{ io.Writer }{io.MultiWriter(w, h)}, 1<<20) // unpackers hand out small pieces
	n, err := io.Copy(b, r)
	err = errors.Join(err, b.Flush())
	if err != nil {
		return 0, fmt.Errorf("%s: %w", e.Name, err)
	}
	if n != e.Size && e.Mode&fs.ModeSymlink == 0 {
		return 0, fmt.Errorf("%s: expected %d bytes, got %d", e.Name, e.Size, n)
	}
	if e.CRC != 0 && h.Sum32() != e.CRC {
		return 0, fmt.Errorf("%s is damaged in the archive (checksum mismatch)", e.Name)
	}
	return h.Sum32(), nil
}
