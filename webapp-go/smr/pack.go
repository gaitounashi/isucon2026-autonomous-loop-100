package smr

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"
	"unsafe"
)

// Pack は初期データの過去分をオンメモリ保持したもの。読み取り専用で、全ノードが同じ中身を持つ。
type Pack struct {
	Init        *InitialData
	Posts       []HistPost
	RMs         []HistRM
	Comments    []HistComment
	Images      []HistImage
	PostIDs     []IDIndex
	RMIDs       []IDIndex
	CommentIDs  []IDIndex
	Strings     []byte
	ImageData   []byte
	imageFile   *os.File
	imageFileSz uint64

	// 前もって計算した署名。SigExp がその期限。
	SigExp   int64
	PostSigs [][32]byte
	RMSigs   [][32]byte
	UserSigs [][32]byte
}

func readPackFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, nil
	}
	return b, nil
}

func mapSlice[T any](path string) ([]T, error) {
	b, err := readPackFile(path)
	if err != nil {
		return nil, err
	}
	var zero T
	size := int(unsafe.Sizeof(zero))
	if len(b)%size != 0 {
		return nil, fmt.Errorf("%s: size %d is not a multiple of %d", path, len(b), size)
	}
	if len(b) == 0 {
		return nil, nil
	}
	return unsafe.Slice((*T)(unsafe.Pointer(&b[0])), len(b)/size), nil
}

func OpenPack(dir string) (*Pack, error) {
	p := &Pack{}
	raw, err := os.ReadFile(filepath.Join(dir, "initial.json"))
	if err != nil {
		return nil, err
	}
	p.Init = &InitialData{}
	if err := json.Unmarshal(raw, p.Init); err != nil {
		return nil, err
	}
	if p.Posts, err = mapSlice[HistPost](filepath.Join(dir, "posts.bin")); err != nil {
		return nil, err
	}
	if p.RMs, err = mapSlice[HistRM](filepath.Join(dir, "realmojis.bin")); err != nil {
		return nil, err
	}
	if p.Comments, err = mapSlice[HistComment](filepath.Join(dir, "comments.bin")); err != nil {
		return nil, err
	}
	if p.Images, err = mapSlice[HistImage](filepath.Join(dir, "images.idx")); err != nil {
		return nil, err
	}
	if p.PostIDs, err = mapSlice[IDIndex](filepath.Join(dir, "post_ids.bin")); err != nil {
		return nil, err
	}
	if p.RMIDs, err = mapSlice[IDIndex](filepath.Join(dir, "realmoji_ids.bin")); err != nil {
		return nil, err
	}
	if p.CommentIDs, err = mapSlice[IDIndex](filepath.Join(dir, "comment_ids.bin")); err != nil {
		return nil, err
	}
	if p.Strings, err = readPackFile(filepath.Join(dir, "strings.bin")); err != nil {
		return nil, err
	}

	loadedDiskSigs := false
	if expRaw := os.Getenv("ISUREAL_SIG_EXP"); expRaw != "" {
		exp, err := strconv.ParseInt(expRaw, 10, 64)
		if err == nil && exp-time.Now().Unix() > 3600 {
			suffix := "." + expRaw + ".bin"
			ps, e1 := mapSlice[[32]byte](filepath.Join(dir, "post_sigs"+suffix))
			rs, e2 := mapSlice[[32]byte](filepath.Join(dir, "rm_sigs"+suffix))
			us, e3 := mapSlice[[32]byte](filepath.Join(dir, "user_sigs"+suffix))
			if e1 == nil && e2 == nil && e3 == nil {
				p.PostSigs, p.RMSigs, p.UserSigs = ps, rs, us
				p.SigExp = exp
				loadedDiskSigs = true
			}
		}
	}
	if !loadedDiskSigs {
		// 公式ベンチ上限 (now + 24h + 1m) 以内の安全な1時間バケット期限で全コア並列プリコンピュート
		exp := ((time.Now().Unix() + 21*3600) / 3600) * 3600
		p.SigExp = exp
		p.precomputeAllSignatures(exp)
	}
	setSigExp(p.SigExp)

	imgPath := filepath.Join(dir, "images.dat")
	p.imageFile, err = os.Open(imgPath)
	if err != nil {
		return nil, err
	}
	st, err := p.imageFile.Stat()
	if err != nil {
		return nil, err
	}
	p.imageFileSz = uint64(st.Size())
	if p.imageFileSz > 0 && p.imageFileSz <= 256<<20 {
		if data, rerr := os.ReadFile(imgPath); rerr == nil && uint64(len(data)) == p.imageFileSz {
			p.ImageData = data
		}
	}
	return p, nil
}

func (p *Pack) precomputeAllSignatures(exp int64) {
	start := time.Now()
	p.PostSigs = make([][32]byte, len(p.Posts))
	p.RMSigs = make([][32]byte, len(p.RMs))
	p.UserSigs = make([][32]byte, len(p.Init.Users))

	keys := make([][32]byte, len(p.Init.Users))
	for i := range p.Init.Users {
		b, _ := hex.DecodeString(p.Init.Users[i].SecretKeyHash)
		copy(keys[i][:], b)
	}

	type sigJob struct {
		key *[32]byte
		id  ID
		out *[32]byte
	}
	jobs := make(chan sigJob, 4096)
	var wg sync.WaitGroup
	workers := runtime.NumCPU()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				*j.out = FullImageSignature(j.key, j.id, exp)
			}
		}()
	}
	for i := range p.Init.Users {
		if id := p.Init.Users[i].ProfileImageID; id != nil {
			if pid, ok := ParseID(*id); ok {
				jobs <- sigJob{&keys[i], pid, &p.UserSigs[i]}
			}
		}
	}
	for i := range p.Posts {
		hp := &p.Posts[i]
		if !hp.DeletedInPack() {
			jobs <- sigJob{&keys[hp.Author], hp.ImageID, &p.PostSigs[i]}
		}
	}
	for i := range p.RMs {
		hr := &p.RMs[i]
		if hr.Replaced == 0 {
			jobs <- sigJob{&keys[hr.Reactor], hr.ImageID, &p.RMSigs[i]}
		}
	}
	close(jobs)
	wg.Wait()
	log.Printf("[smr] precomputed %d+%d+%d signatures for exp=%d in %s",
		len(p.Init.Users), len(p.Posts), len(p.RMs), exp, time.Since(start))
}

// Warm は先頭部分の画像を OS ページキャッシュへ読む（ImageData オンメモリ時は不要）。
func (p *Pack) Warm(dir string) {
	if len(p.ImageData) > 0 || p.imageFile == nil {
		return
	}
	buf := make([]byte, 1<<20)
	remain := int64(p.Init.PrefixLen)
	if remain > int64(p.imageFileSz) {
		remain = int64(p.imageFileSz)
	}
	var off int64
	for remain > 0 {
		n, err := p.imageFile.ReadAt(buf[:min(remain, int64(len(buf)))], off)
		off += int64(n)
		remain -= int64(n)
		if err != nil {
			break
		}
	}
}

func (p *Pack) str(off uint32, n uint16) string {
	if n == 0 {
		return ""
	}
	return string(p.Strings[off : off+uint32(n)])
}

func findIndex(idx []IDIndex, id ID) (uint32, bool) {
	i := sort.Search(len(idx), func(i int) bool { return bytes.Compare(idx[i].ID[:], id[:]) >= 0 })
	if i < len(idx) && idx[i].ID == id {
		return idx[i].Idx, true
	}
	return 0, false
}

func (p *Pack) FindImage(id ID) *HistImage {
	imgs := p.Images
	lo, hi := 0, len(imgs)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		c := bytes.Compare(imgs[m].ID[:], id[:])
		if c == 0 {
			return &imgs[m]
		}
		if c < 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return nil
}

// SliceImage はオンメモリ保持された過去画像のスライスを直接返す（ゼロコピー）。
func (p *Pack) SliceImage(e *HistImage) ([]byte, bool) {
	if len(p.ImageData) > 0 && e.Off+uint64(e.Len) <= uint64(len(p.ImageData)) {
		return p.ImageData[e.Off : e.Off+uint64(e.Len)], true
	}
	return nil, false
}

// ReadImage は過去の画像の本体を buf へ読む。手元のファイルに無ければ false を返す。
func (p *Pack) ReadImage(e *HistImage, buf []byte) (bool, error) {
	if sl, ok := p.SliceImage(e); ok {
		copy(buf[:e.Len], sl)
		return true, nil
	}
	if e.Off+uint64(e.Len) > p.imageFileSz {
		return false, nil
	}
	_, err := p.imageFile.ReadAt(buf[:e.Len], int64(e.Off))
	return err == nil, err
}
