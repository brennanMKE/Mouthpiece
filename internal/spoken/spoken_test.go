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
		{"en", "Changed main_test.go and v0.1.0, 3 of 12 tests failed.", "Changed main test dot go and v0.1.0, 3 of 12 tests failed."},
		{"en", "Open http://127.0.0.1:8090. Then http://localhost:80/x?y=1, now", "Open local host port 8090. Then local host port 80, now"},
		{"en", "See https://docs.example.com/a/b.html.", "See docs dot example dot com."},
		{"en", "I edited internal/setup/setup.go, ~/notes.txt and README.md.", "I edited internal slash setup slash setup dot go, notes dot text and read me dot M D."},
		{"en", "Commit d8efb0ee8f71 of 1234567 in defaced facade", "Commit D 8 E F B 0 E of 1234567 in defaced facade"},
		{"en", "Use the --dry-run flag -- or not -- with macOS 14+ && npm", "Use the dry run flag -- or not -- with mac O S 14 or more and N P M"},
		{"en", "It ends here.Go on, e.g. at 3.5 or 1.md5", "It ends here.Go on, e.g. at 3.5 or 1.md5"},
		{"en", "Q&A with AT&T, Node.js, C++, 1+1", "Q&A with AT&T, Node dot J S, C++, 1+1"},
		{"ko", "README.md 파일과 main.go를 고쳤어요.", "리드미 점 엠디 파일과 main 점 고를 고쳤어요."},
		{"ko", "1.5초 걸렸고 162MB를 받았어요.", "1.5초 걸렸고 162메가바이트를 받았어요."},
		{"ko", "http://127.0.0.1:8090을 여세요.", "로컬호스트 포트 팔공구공을 여세요."},
		{"fr", "J'ai modifié main.go, README.md et data.json.", "J'ai modifié main point go, read me point M D et data point json."},
		{"de", "Commit d8efb0e, mit --dry-run && macOS 14+.", "Commit D 8 E F B 0 E, mit dry run und macOS 14 oder höher."},
		{"ru", "Откройте http://127.0.0.1:8090 или http://localhost:3000.", "Откройте localhost порт 80 90 или localhost порт 3000."},
		{"zh", "我修改了main.go。", "我修改了main 点 go。"},
		{"ja", "main.go", "main.go"},
		{"en", "Call 010-1234-5678 on Wi-Fi", "Call 010-1234-5678 on Wi-Fi"},
	} {
		if got := Text(test.in, test.language); got != test.want {
			t.Errorf("%q\n got %q\nwant %q", test.in, got, test.want)
		}
	}
}
