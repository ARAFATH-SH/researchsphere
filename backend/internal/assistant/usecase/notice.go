package usecase

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// noticeText is what a user reads before the first use (AI-8.3); {provider} names who gets
// the text and {limit} is the daily limit. Its version is a hash of the rendered text, so a
// change of wording, provider or limit asks every user again without anyone raising a number.
const noticeText = `Before you use the writing assistant

When you ask the assistant for help, ResearchSphere sends text from your project to an outside language model run by {provider}. Nothing is sent unless you ask.

- To explain a compile error, it sends the error message, the file name and the 20 lines around the error.
- To draft a title, an abstract or keywords, it sends the text of the project's main file, without comments and without the preamble (the part before \begin{document}). No other file is sent.

ResearchSphere does not store the text it sends or the answer. It records only the kind of each request, when it was made, the model that answered and whether you used the suggestion.

The assistant's answers are AI-generated and can be wrong; check them before you use them. You can make {limit} requests a day. You can withdraw your agreement at any time in the assistant panel.`

// Notice is the notice for a provider and a daily limit.
func Notice(provider string, limit int) string {
	if provider == "" {
		provider = "no provider (the assistant is not available)"
	}
	return strings.NewReplacer("{provider}", provider, "{limit}", strconv.Itoa(limit)).Replace(noticeText)
}

// NoticeVersion identifies a notice's exact text: the first 16 bytes of its SHA-256, in
// lowercase hexadecimal (domain.ValidNoticeVersion).
func NoticeVersion(notice string) string {
	sum := sha256.Sum256([]byte(notice))
	return hex.EncodeToString(sum[:16])
}
