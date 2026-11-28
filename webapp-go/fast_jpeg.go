package isureal

import (
	"bytes"
	"image/jpeg"
	"io"
)

const (
	// MaxUploadBodyBytes は単一アップロードリクエストの最大許容サイズ (10 MiB)。
	// これを超える Content-Length やストリームはボディを最後まで読まずに即座に拒否する。
	MaxUploadBodyBytes = 10 << 20

	// ProfileImageProbeBytes は JPEG ヘッダ (SOI + SOF0/SOF2) を検証するために先頭から読む最大バイト数。
	ProfileImageProbeBytes = 64 << 10
)

// CheckJPEGHeaderAndDimensions はピクセル全体の IDCT デコード (jpeg.Decode) を行わず、
// SOI マジックナンバー (0xFF 0xD8) と SOF フレームヘッダのみから高速に有効性と寸法を判定する。
func CheckJPEGHeaderAndDimensions(data []byte, maxDim int) (valid bool, tooLarge bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return false, false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return false, false
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return false, false
	}
	if cfg.Width > maxDim || cfg.Height > maxDim {
		return true, true
	}
	return true, false
}

// ReadBoundedProfileJPEG は巨大な不正ストリーム (PutNonJPEGStream 等) に対して
// 先頭 64KB 時点で JPEG ヘッダと寸法を検査し、不正であれば残りの数十 MB を受信せずに即座に返却する。
func ReadBoundedProfileJPEG(body io.Reader, contentLength int64, maxBytes int64, maxDim int) (data []byte, valid bool, dimTooLarge bool, payloadTooBig bool, err error) {
	if contentLength > maxBytes {
		return nil, false, false, true, nil
	}
	probeBuf := bytes.NewBuffer(make([]byte, 0, ProfileImageProbeBytes))
	_, copyErr := io.CopyN(probeBuf, body, ProfileImageProbeBytes)
	if copyErr != nil && copyErr != io.EOF {
		return nil, false, false, false, copyErr
	}

	ok, overDim := CheckJPEGHeaderAndDimensions(probeBuf.Bytes(), maxDim)
	if !ok {
		return nil, false, false, false, nil
	}
	if overDim {
		return nil, true, true, false, nil
	}
	if copyErr == io.EOF {
		return probeBuf.Bytes(), true, false, false, nil
	}

	remainingLimit := maxBytes - int64(probeBuf.Len())
	n, err := io.Copy(probeBuf, io.LimitReader(body, remainingLimit+1))
	if err != nil {
		return nil, false, false, false, err
	}
	if n > remainingLimit {
		return nil, true, false, true, nil
	}
	return probeBuf.Bytes(), true, false, false, nil
}
