package aiconv_test

import (
	"fmt"

	"github.com/kuangjm123/aiconv"
)

func ExampleConvertRequest() {
	out, err := aiconv.ConvertRequest(aiconv.Chat, aiconv.Anthropic, []byte(`{
		"model": "gpt-4.1",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "content": "hi"}
		]
	}`), nil)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%s\n", out)
	// Output:
	// {"max_tokens":16384,"messages":[{"content":[{"text":"hi","type":"text"}],"role":"user"}],"model":"gpt-4.1","stream":false,"system":"be brief"}
}
