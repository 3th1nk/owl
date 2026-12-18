package html

import "regexp"

// The constants and regexps below are copied from mozilla/readability's
// Readability.js (Apache-2.0); literals are kept identical for easy cross-reference.

// Flag bits controlling extraction behavior.
const (
	flagStripUnlikelys     = 0x1
	flagWeightClasses      = 0x2
	flagCleanConditionally = 0x4
)

const (
	nTopCandidates = 5   // number of top candidates kept for comparison
	charThreshold  = 500 // minimum content length in characters to return an article
)

// tagsToScore are the tags scored by default.
var tagsToScore = map[string]bool{
	"SECTION": true, "H2": true, "H3": true, "H4": true, "H5": true,
	"H6": true, "P": true, "TD": true, "PRE": true,
}

// unlikelyRoles corresponds to UNLIKELY_ROLES.
var unlikelyRoles = map[string]bool{
	"menu": true, "menubar": true, "complementary": true, "navigation": true,
	"alert": true, "alertdialog": true, "dialog": true,
}

// divToPElems corresponds to DIV_TO_P_ELEMS.
var divToPElems = map[string]bool{
	"BLOCKQUOTE": true, "DL": true, "DIV": true, "IMG": true, "OL": true,
	"P": true, "PRE": true, "TABLE": true, "UL": true,
}

// alterToDivExceptions corresponds to ALTER_TO_DIV_EXCEPTIONS.
var alterToDivExceptions = map[string]bool{
	"DIV": true, "ARTICLE": true, "SECTION": true, "P": true, "OL": true, "UL": true,
}

// presentationalAttributes corresponds to PRESENTATIONAL_ATTRIBUTES.
var presentationalAttributes = []string{
	"align", "background", "bgcolor", "border", "cellpadding", "cellspacing",
	"frame", "hspace", "rules", "style", "valign", "vspace",
}

// deprecatedSizeAttributeElems corresponds to DEPRECATED_SIZE_ATTRIBUTE_ELEMS.
var deprecatedSizeAttributeElems = map[string]bool{
	"TABLE": true, "TH": true, "TD": true, "HR": true, "PRE": true,
}

// phrasingElems corresponds to PHRASING_ELEMS.
var phrasingElems = map[string]bool{
	"ABBR": true, "AUDIO": true, "B": true, "BDO": true, "BR": true,
	"BUTTON": true, "CITE": true, "CODE": true, "DATA": true, "DATALIST": true,
	"DFN": true, "EM": true, "EMBED": true, "I": true, "IMG": true,
	"INPUT": true, "KBD": true, "LABEL": true, "MARK": true, "MATH": true,
	"METER": true, "NOSCRIPT": true, "OBJECT": true, "OUTPUT": true,
	"PROGRESS": true, "Q": true, "RUBY": true, "SAMP": true, "SCRIPT": true,
	"SELECT": true, "SMALL": true, "SPAN": true, "STRONG": true, "SUB": true,
	"SUP": true, "TEXTAREA": true, "TIME": true, "VAR": true, "WBR": true,
}

// readabilityRegexps corresponds to REGEXPS with literals copied verbatim.
var readabilityRegexps = struct {
	unlikelyCandidates   *regexp.Regexp
	okMaybeItsACandidate *regexp.Regexp
	positive             *regexp.Regexp
	negative             *regexp.Regexp
	extraneous           *regexp.Regexp
	videos               *regexp.Regexp
	shareElements        *regexp.Regexp
	whitespace           *regexp.Regexp
	hasContent           *regexp.Regexp
	hashUrl              *regexp.Regexp
	commas               *regexp.Regexp
	adWords              *regexp.Regexp
	loadingWords         *regexp.Regexp
}{
	unlikelyCandidates: regexp.MustCompile(
		`(?i)-ad-|ai2html|banner|breadcrumbs|combx|comment|community|cover-wrap|disqus|extra|footer|gdpr|header|legends|menu|related|remark|replies|rss|shoutbox|sidebar|skyscraper|social|sponsor|supplemental|ad-break|agegate|pagination|pager|popup|yom-remote`),
	okMaybeItsACandidate: regexp.MustCompile(`(?i)and|article|body|column|content|main|mathjax|shadow`),
	positive: regexp.MustCompile(
		`(?i)article|body|content|entry|hentry|h-entry|main|page|pagination|post|text|blog|story`),
	negative: regexp.MustCompile(
		`(?i)-ad-|hidden|^hid$| hid$| hid |^hid |banner|combx|comment|com-|contact|footer|gdpr|masthead|media|meta|outbrain|promo|related|scroll|share|shoutbox|sidebar|skyscraper|sponsor|shopping|tags|widget`),
	extraneous: regexp.MustCompile(
		`(?i)print|archive|comment|discuss|e[-]?mail|share|reply|all|login|sign|single|utility`),
	videos: regexp.MustCompile(
		`(?i)//(www\.)?((dailymotion|youtube|youtube-nocookie|player\.vimeo|v\.qq|bilibili|live\.bilibili)\.com|(archive|upload\.wikimedia)\.org|player\.twitch\.tv)`),
	shareElements: regexp.MustCompile(`(?i)(\b|_)(share|sharedaddy)(\b|_)`),
	whitespace:    regexp.MustCompile(`^\s*$`),
	hasContent:    regexp.MustCompile(`\S$`),
	hashUrl:       regexp.MustCompile(`^#.+`),
	// Multilingual commas (Latin, Sindhi, Chinese, etc.); JS source uses \uXXXX, RE2 uses \x{}.
	commas: regexp.MustCompile(`\x{002C}|\x{060C}|\x{FE50}|\x{FE10}|\x{FE11}|\x{2E41}|\x{2E34}|\x{2E32}|\x{FF0C}`),
	adWords: regexp.MustCompile(
		`(?i)^(ad(vertising|vertisement)?|pub(licité)?|werb(ung)?|广告|Реклама|Anuncio)$`),
	loadingWords: regexp.MustCompile(
		`(?i)^((loading|正在加载|Загрузка|chargement|cargando)(…|\.\.\.)?)$`),
}

// Sentence-ending period matcher for sibling paragraph checks (JS inline regex /\.( |$)/).
var dotFollowedBySpace = regexp.MustCompile(`\.( |$)`)

// Hidden-declaration checks on inline styles (JS _isProbablyVisible style checks).
var (
	displayNoneRe      = regexp.MustCompile(`(?i)display\s*:\s*none`)
	visibilityHiddenRe = regexp.MustCompile(`(?i)visibility\s*:\s*hidden`)
)
