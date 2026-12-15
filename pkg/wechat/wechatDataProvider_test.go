package wechat

import "testing"

func TestWechatResourcePath(t *testing.T) {
	provider := &WechatDataProvider{
		prefixResPath: "/User/wxid_test",
		SelfInfo:      &WeChatUserInfo{UserName: "wxid_test"},
	}
	tests := map[string]string{
		`wxid_test\FileStorage\Image\a.jpg`:                            "/User/wxid_test/FileStorage/Image/a.jpg",
		"/Users/test/Library/WeChat/wxid_test/FileStorage/Image/a.jpg": "/User/wxid_test/FileStorage/Image/a.jpg",
		"FileStorage/Image/a.jpg":                                      "/User/wxid_test/FileStorage/Image/a.jpg",
		"https://example.com/a.jpg":                                    "https://example.com/a.jpg",
	}
	for input, expected := range tests {
		if actual := provider.wechatResourcePath(input); actual != expected {
			t.Errorf("wechatResourcePath(%q) = %q, want %q", input, actual, expected)
		}
	}
}
