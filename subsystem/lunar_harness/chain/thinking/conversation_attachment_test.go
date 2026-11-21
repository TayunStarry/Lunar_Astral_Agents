package thinking

// conversation_attachment_test.go 消息缓存里的附件标签：按类型显示，不把地址片段当文件名。

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/mediaobject"
)

// TestNormalizeRecordKeepsAudioTranscript 重启载入缓存时保留音频附件的句柄与转写文本。
//
// 回归场景：语音消息正文为空，转写只存在附件 text 里；载入时丢掉这两个字段，
// 历史语音会显示「没有可用的转写文本」，并在下次写盘时把转写永久抹掉。
func TestNormalizeRecordKeepsAudioTranscript(t *testing.T) {
	record := normalizeRecord(map[string]any{
		"id":         "1a1feb8abf5dlbe6q",
		"role":       RoleUser,
		"categories": []any{"voice"},
		"content":    "",
		"sender":     "钛宇星光阁",
		"attachments": []any{map[string]any{
			"type":   "audio",
			"label":  "语音",
			"handle": "@A.3",
			"text":   "【语音转写】我喜欢长按选文字的功能",
		}},
		"timestamp": float64(1795274877941),
	})
	if record == nil {
		t.Fatal("应生成消息记录")
	}
	if len(record.Attachments) != 1 {
		t.Fatalf("附件数不正确: 期望 1，实得 %d", len(record.Attachments))
	}
	att := record.Attachments[0]
	if att.Handle != "@A.3" {
		t.Fatalf("音频句柄丢失: %q", att.Handle)
	}
	if att.Text != "【语音转写】我喜欢长按选文字的功能" {
		t.Fatalf("转写文本丢失: %q", att.Text)
	}
}

// TestBuildUserRecordAttachmentLabel 图片 / 视频附件标签固定为类型名。
//
// 回归场景：QQ 图传的图片引用是 data URI，按地址末段取名字会把 base64 尾巴
// （如 "5JlkPQAAAABJRU5ErkJggg=="）显示在图片角标上。
func TestBuildUserRecordAttachmentLabel(t *testing.T) {
	cases := []struct {
		name    string
		item    ContentItem
		wantTyp string
		want    string
	}{
		{
			name: "data_uri_image",
			item: ContentItem{Type: ContentImageStatic, ImageStatic: &mediaobject.ImageStaticPayload{Ref: mediaobject.Ref{
				Source: mediaobject.SourceQQPrivate,
				URL:    "data:image/png;base64,iVBORw0KGgoAAAANSUhEUg==",
				MIME:   "image/png",
			}}},
			wantTyp: "image",
			want:    "图片",
		},
		{
			name: "hashed_local_image",
			item: ContentItem{Type: ContentImageStatic, ImageStatic: &mediaobject.ImageStaticPayload{Ref: mediaobject.Ref{
				Source: mediaobject.SourceClientUpload,
				URL:    "/file/read/multimedia/637613ffa72b5c0b.jpg",
				MIME:   "image/jpeg",
			}}},
			wantTyp: "image",
			want:    "图片",
		},
		{
			name: "video",
			item: ContentItem{Type: ContentVideo, Video: &mediaobject.VideoPayload{Ref: mediaobject.Ref{
				Source: mediaobject.SourceClientUpload,
				URL:    "/file/read/multimedia/637613ffa72b5c0b.mp4",
				MIME:   "video/mp4",
			}}},
			wantTyp: "video",
			want:    "视频",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := buildUserRecordWithID("", []ContentItem{tc.item})
			if record == nil {
				t.Fatal("应生成消息记录")
			}
			if len(record.Attachments) != 1 {
				t.Fatalf("附件数不正确: 期望 1，实得 %d", len(record.Attachments))
			}
			att := record.Attachments[0]
			if att.Type != tc.wantTyp {
				t.Fatalf("附件类型不正确: 期望 %s，实得 %s", tc.wantTyp, att.Type)
			}
			if att.Label != tc.want {
				t.Fatalf("附件标签不正确: 期望 %q，实得 %q", tc.want, att.Label)
			}
			if att.Src == "" {
				t.Fatal("附件地址不得为空")
			}
		})
	}
}
