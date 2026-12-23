package spoken

import "testing"

func TestText(t *testing.T) {
	for _, test := range []struct{ language, in, want string }{
		{"ko", "전화번호는 010-1234-5678입니다.", "전화번호는 공일공, 일이삼사, 오육칠팔입니다."},
		{"ko", "01012345678로 전화하세요.", "공일공, 일이삼사, 오육칠팔로 전화하세요."},
		{"ko", "02-123-4567 또는 1588-1234", "공이, 일이삼, 사오육칠 또는 일오팔팔, 일이삼사"},
		{"ko", "Apple TV에서 Netflix를 켜고 WiFi와 Wi-Fi를", "애플 티브이에서 넷플릭스를 켜고 와이파이와 와이파이를"},
		{"ko", "TV는 HDMI 2번, 오후 3시 30분, 15,000원, 2026-12-23", "티브이는 에이치디엠아이 2번, 오후 3시 30분, 15,000원, 2026-12-23"},
		{"ko", "algorithm 1234 PINEAPPLE", "algorithm 1234 PINEAPPLE"},
		{"en", "Call 010-1234-5678 on Wi-Fi", "Call 010-1234-5678 on Wi-Fi"},
	} {
		if got := Text(test.in, test.language); got != test.want {
			t.Errorf("%q\n got %q\nwant %q", test.in, got, test.want)
		}
	}
}
