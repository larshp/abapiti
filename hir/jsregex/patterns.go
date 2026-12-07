// Package jsregex holds reviewed JavaScript-to-PCRE/RE2 regex translations.
package jsregex

// Pinned abaplint patterns reviewed as ASCII token grammars.
// Dot excludes all four JS line terminators; word/digit remain ASCII.
// Reviewed maps pattern/flags to a compiled language and an optional whole-input
// exclusion. Do not mutate: both target emitters and the Go runtime use it.
var Reviewed = map[string][2]string{
	// These non-u naming classes use a literal hyphen adjacent to \\d.
	// Review the exact languages, not arbitrary legacy class ranges.
	`^(\/[A-Z_\d]{3,8}\/)?[A-Z_-\d<> ]+$/i`: {`^(/[A-Za-z_0-9]{3,8}/)?[A-Za-z_0-9<> \-]+\z`, ""},
	`^[A-Z_-\d/<> ]+$/i`:                    {`^[A-Za-z_0-9/<> \-]+\z`, ""},
	// The empty case-insensitive constructor used by ClassAttributeNames.
	`/i`: {`(?:)`, ""},
	// Exact bounded ASCII naming grammars; not general bounded-repeat support.
	`^((\/[A-Z_\d]{3,8}\/)|[a-zA-Z0-9]{3}|CI_)\w+$/`: {`^((/[A-Z_0-9]{3,8}/)|[a-zA-Z0-9]{3}|CI_)[A-Za-z0-9_]+\z`, ""},
	`^[a-zA-Z]{1,3}_.*$/i`:                           {`^[A-Za-z]{1,3}_[^\n\r\x{2028}\x{2029}]*\z`, ""},
	`\s+/g`:                                          {execSpace + `+`, ""},
	`[.{,]DEFAULTSEARCHELEMENT:TRUE/`:                {`[.{,]DEFAULTSEARCHELEMENT:TRUE`, ""},
	`[.{,]SEARCHABLE:TRUE/`:                          {`[.{,]SEARCHABLE:TRUE`, ""},
	`\/\/.*$/gm`:                                     {`//[^\n\r\x{2028}\x{2029}]*`, ""},
	`''/g`:                                           {`''`, ""},
	`\bdefine\s+(?:\w+\s+)*?behavior\s+for\s+([\w/]+)(?:\s+alias\s+(\w+))?/gi`: {`\b[dD][eE][fF][iI][nN][eE]` + execSpace + `+(?:[A-Za-z0-9_]+` + execSpace + `+)*?[bB][eE][hH][aA][vV][iI][oO][rR]` + execSpace + `+[fF][oO][rR]` + execSpace + `+([A-Za-z0-9_/]+)(?:` + execSpace + `+[aA][lL][iI][aA][sS]` + execSpace + `+([A-Za-z0-9_]+))?`, ""},
	"(a)(b)/g":                          {"(a)(b)", ""},
	"(a)(b)/y":                          {"(a)(b)", ""},
	"a/y":                               {"a", ""},
	"a*/g":                              {"a*", ""},
	"^a/g":                              {"^a", ""},
	" +\\r?$/":                          {" +\\r?$", ""},
	"[\\u007f-\\uffff]/":                {"[\\x{007f}-\\x{ffff}]", ""},
	"\\r.+$/":                           {"\\r[^\\n\\r\\x{2028}\\x{2029}]+$", ""},
	"label\\s*:\\s*'((?:[^']|'')*)'/gi": {"[lL][aA][bB][eE][lL][\\x{0009}-\\x{000D}\\x{0020}\\x{00A0}\\x{1680}\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}\\x{FEFF}]*:[\\x{0009}-\\x{000D}\\x{0020}\\x{00A0}\\x{1680}\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}\\x{FEFF}]*'((?:[^']|'')*)'", ""},

	// MessageStatement.literalValue: quoted ABAP literals, used only by test().
	// The single unnested capture under * reports its last iteration in both
	// engines; negated classes include line terminators in both.
	"^'([^']|'')*'$/": {`^'([^']|'')*'\z`, ""},
	"^`([^`]|``)*`$/": {"^`([^`]|``)*`\\z", ""},
	// constantOperand digits: \1 repeats an optional quote. The language is
	// q digits q, q in {"", ', `}; mismatched quote pairs are the whole-input
	// exclusion, and groups 1 and 2 keep their JS numbering.
	"^(['`]?)(\\d+)\\1$/": {"^(['`]?)([0-9]+)['`]?\\z", "^(?:[0-9]+['`]|'[0-9]+`?|`[0-9]+'?)\\z"},
	// DataDefinition.findDescription.
	`^'([\s\S]*)'$/`: {`^'([\s\S]*)'\z`, ""},
	// rename escape(): every RegExp syntax character.
	`[.*+?^${}()|[\]\\]/g`: {`[.*+?^${}()|\[\]\\]`, ""},
	// AbapdocHtmlTag: greedy [^<>]* may take "/" before the optional "/".
	`<\/?([a-zA-Z][\w-]*)(\s[^<>]*)?\/?>/g`:   {`</?([a-zA-Z][A-Za-z0-9_\-]*)(` + execSpace + `[^<>]*)?/?>`, ""},
	`^@(parameter|raising|exception)(\s|$)/i`: {`^@(` + asciiFold("parameter") + `|` + asciiFold("raising") + `|` + asciiFold("exception") + `)(` + execSpace + `|\z)`, ""},
	// AbapdocShorttextLength: RE2 leftmost-first keeps the lazy body choice.
	`<p\s[^>]*class\s*=\s*"shorttext(?:\s+synchronized)?"[^>]*>([\s\S]*?)<\/p>/gi`: {`<[pP]` + execSpace + `[^>]*` + asciiFold("class") + execSpace + `*=` + execSpace + `*"` + asciiFold("shorttext") + `(?:` + execSpace + `+` + asciiFold("synchronized") + `)?"[^>]*>([\s\S]*?)</[pP]>`, ""},
	`\n/g`: {`\n`, ""},
	`\r$/`: {`\r\z`, ""},
	// UnnecessaryLoopGuard: lazy table name before IS [NOT] INITIAL.
	`^(.+?)\s+IS\s+(?:NOT\s+)?INITIAL\s*$/`: {`^([^\n\r\x{2028}\x{2029}]+?)` + execSpace + `+IS` + execSpace + `+(?:NOT` + execSpace + `+)?INITIAL` + execSpace + `*\z`, ""},

	"<CLSPROXY>(.)</CLSPROXY>/":   {"<CLSPROXY>([^\\n\\r\\x{2028}\\x{2029}])</CLSPROXY>", ""},
	"(a)(b)/":                     {"(a)(b)", ""},
	"&/g":                         {"&", ""},
	"&&/g":                        {"&&", ""},
	"a/g":                         {"a", ""},
	"<CLSPROXY>(.)<\\/CLSPROXY>/": {"<CLSPROXY>([^\\n\\r\\x{2028}\\x{2029}])</CLSPROXY>", ""},

	" /g":                        {" ", ""},
	"\"/g":                       {"\"", ""},
	"#/g":                        {"#", ""},
	"%23/g":                      {"%23", ""},
	"%3c/g":                      {"%3c", ""},
	"%3e/g":                      {"%3e", ""},
	"&amp;/g":                    {"&amp;", ""},
	"&apos;/g":                   {"&apos;", ""},
	"&gt;/g":                     {"&gt;", ""},
	"&lt;/g":                     {"&lt;", ""},
	"&quot;/g":                   {"&quot;", ""},
	"'/g":                        {"'", ""},
	",$/":                        {",$", ""},
	"-/g":                        {"-", ""},
	".*/":                        {"[^\\n\\r\\x{2028}\\x{2029}]*", ""},
	"[\\w\\/]+/":                 {"[A-Za-z0-9_/]+", ""},
	"[\\w~]+/":                   {"[A-Za-z0-9_~]+", ""},
	"\\(.+$/":                    {"\\([^\\n\\r\\x{2028}\\x{2029}]+$", ""},
	"\\.clas\\.abap$/":           {"\\.clas\\.abap$", ""},
	"\\.screen\\_\\d+\\.abap$/i": {"\\.[Ss][Cc][Rr][Ee][Ee][Nn]_[0-9]+\\.[Aa][Bb][Aa][Pp]$", ""},
	"\\//g":                      {"/", ""},
	"\\[\\]$/":                   {"\\[\\]$", ""},
	"\\\\/g":                     {"\\\\", ""},
	"\\u000b/g":                  {"\\x{000b}", ""},
	"\\u00a0/g":                  {"\\x{00a0}", ""},
	"^!/":                        {"^!", ""},
	"^!?((\\w*\\/\\w+\\/)|(\\w*\\/\\w+\\/)*[\\w\\*$%#]+)$/":      {"^!?(([A-Za-z0-9_]*/[A-Za-z0-9_]+/)|([A-Za-z0-9_]*/[A-Za-z0-9_]+/)*[A-Za-z0-9_\\*$%#]+)$", ""},
	"^!?(\\/\\w+\\/)?\\w+$/":                                     {"^!?(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+$", ""},
	"^!?[\\w%$\\*\\/\\?<>]+$/":                                   {"^!?[A-Za-z0-9_%$\\*/\\?<>]+$", ""},
	"^!?\\w*(\\/\\w+\\/)?\\w+$/":                                 {"^!?[A-Za-z0-9_]*(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+$", ""},
	"^!?\\w*(\\/\\w{3,}\\/)?\\w+$/":                              {"^!?[A-Za-z0-9_]*(/[A-Za-z0-9_]{3,}/)?[A-Za-z0-9_]+$", ""},
	"^#[A-Z][A-Z0-9_]*$/i":                                       {"^#[A-Za-z][A-Za-z0-9_]*$", ""},
	"^%?\\w+$/":                                                  {"^%?[A-Za-z0-9_]+$", ""},
	"^&?\\*?(\\/\\w+\\/)?[\\w\\*\\$]+(~\\w+)?$/":                 {"^&?\\*?(/[A-Za-z0-9_]+/)?[A-Za-z0-9_\\*\\$]+(~[A-Za-z0-9_]+)?$", ""},
	"^&|&?((\\w*\\/\\w+\\/)|(\\w*\\/\\w+\\/)?[\\w\\*$%\\?#]+)$/": {"^&|&?(([A-Za-z0-9_]*/[A-Za-z0-9_]+/)|([A-Za-z0-9_]*/[A-Za-z0-9_]+/)?[A-Za-z0-9_\\*$%\\?#]+)$", ""},
	"^'.*'$/":          {"^'[^\\n\\r\\x{2028}\\x{2029}]*'$", ""},
	"^('.*')|(`.*`)$/": {"^('[^\\n\\r\\x{2028}\\x{2029}]*')|(`[^\\n\\r\\x{2028}\\x{2029}]*`)$", ""},
	"^((\\w*\\/\\w+\\/)|(\\w*\\/\\w+\\/)?[\\w\\*$%]+)$/": {"^(([A-Za-z0-9_]*/[A-Za-z0-9_]+/)|([A-Za-z0-9_]*/[A-Za-z0-9_]+/)?[A-Za-z0-9_\\*$%]+)$", ""},
	"^(0?[1-9]|[1234567][0-9]|8[0-3])$/":                 {"^(0?[1-9]|[1234567][0-9]|8[0-3])$", ""},
	"^(?!(?:DEPTH|MULTIPLE|ORPHAN|CACHE|CYCLE|LOAD|GENERATE|RETAIN|DEPTH)$)(\\/\\w+\\/)?(\\*?\\w+~(\\/\\w+\\/)?(\\w+|\\*)|\\w+)$/i":                                                          {"^(/[A-Za-z0-9_]+/)?(\\*?[A-Za-z0-9_]+~(/[A-Za-z0-9_]+/)?([A-Za-z0-9_]+|\\*)|[A-Za-z0-9_]+)$", "^(?:[Dd][Ee][Pp][Tt][Hh]|[Mm][Uu][Ll][Tt][Ii][Pp][Ll][Ee]|[Oo][Rr][Pp][Hh][Aa][Nn]|[Cc][Aa][Cc][Hh][Ee]|[Cc][Yy][Cc][Ll][Ee]|[Ll][Oo][Aa][Dd]|[Gg][Ee][Nn][Ee][Rr][Aa][Tt][Ee]|[Rr][Ee][Tt][Aa][Ii][Nn]|[Dd][Ee][Pp][Tt][Hh])$"},
	"^(?!(?:FROM|BETWEEN|WHERE)$)(\\/\\w+\\/)?(\\w+~(\\w+|\\*)|\\w+)$/i":                                                                                                                     {"^(/[A-Za-z0-9_]+/)?([A-Za-z0-9_]+~([A-Za-z0-9_]+|\\*)|[A-Za-z0-9_]+)$", "^(?:[Ff][Rr][Oo][Mm]|[Bb][Ee][Tt][Ww][Ee][Ee][Nn]|[Ww][Hh][Ee][Rr][Ee])$"},
	"^(?!(?:FROM|INTO|HAVING|FOR|DISTINCT|UNION|INTERSECT|EXCEPT|NOT|WHEN|CASE|AS|APPENDING|WHERE|CONNECTION|EXISTS|INSERT|MODIFY)$)(\\/\\w+\\/)?(\\*?\\w+~(\\/\\w+\\/)?(\\w+|\\*)|\\w+)$/i": {"^(/[A-Za-z0-9_]+/)?(\\*?[A-Za-z0-9_]+~(/[A-Za-z0-9_]+/)?([A-Za-z0-9_]+|\\*)|[A-Za-z0-9_]+)$", "^(?:[Ff][Rr][Oo][Mm]|[Ii][Nn][Tt][Oo]|[Hh][Aa][Vv][Ii][Nn][Gg]|[Ff][Oo][Rr]|[Dd][Ii][Ss][Tt][Ii][Nn][Cc][Tt]|[Uu][Nn][Ii][Oo][Nn]|[Ii][Nn][Tt][Ee][Rr][Ss][Ee][Cc][Tt]|[Ee][Xx][Cc][Ee][Pp][Tt]|[Nn][Oo][Tt]|[Ww][Hh][Ee][Nn]|[Cc][Aa][Ss][Ee]|[Aa][Ss]|[Aa][Pp][Pp][Ee][Nn][Dd][Ii][Nn][Gg]|[Ww][Hh][Ee][Rr][Ee]|[Cc][Oo][Nn][Nn][Ee][Cc][Tt][Ii][Oo][Nn]|[Ee][Xx][Ii][Ss][Tt][Ss]|[Ii][Nn][Ss][Ee][Rr][Tt]|[Mm][Oo][Dd][Ii][Ff][Yy])$"},
	"^(Z|Y|LT?CL_|TY_|LIF_)/i":                   {"^([Zz]|[Yy]|[Ll][Tt]?[Cc][Ll]_|[Tt][Yy]_|[Ll][Ii][Ff]_)", ""},
	"^(\\/[A-Z_\\d]{3,8}\\/)?[A-Z_\\d<> ]+$/i":   {"^(/[A-Za-z_0-9]{3,8}/)?[A-Za-z_0-9<> ]+$", ""},
	"^(\\/\\w+\\/)?(?!\\*)[\\w\\d_\\*\\~%]+$/":   {"^(/[A-Za-z0-9_]+/)?[A-Za-z0-9_0-9_~%][A-Za-z0-9_0-9_\\*~%]*$", ""},
	"^(\\/\\w+\\/)?L.+XX$/":                      {"^(/[A-Za-z0-9_]+/)?L[^\\n\\r\\x{2028}\\x{2029}]+XX$", ""},
	"^(\\/\\w+\\/)?[\\w\\*%\\?$&]+>?$/":          {"^(/[A-Za-z0-9_]+/)?[A-Za-z0-9_\\*%\\?$&]+>?$", ""},
	"^(\\/\\w+\\/)?\\w+(~\\w+)?$/":               {"^(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+(~[A-Za-z0-9_]+)?$", ""},
	"^(\\/\\w+\\/)?\\w+~$/":                      {"^(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+~$", ""},
	"^(\\/\\w+\\/)?\\w+~(\\/\\w+\\/)?\\w+$/":     {"^(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+~(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+$", ""},
	"^.+$/":                                      {"^[^\\n\\r\\x{2028}\\x{2029}]+$", ""},
	"^<?(\\/\\w+\\/)?[\\w%#]+(~\\w+)?>?$/":       {"^<?(/[A-Za-z0-9_]+/)?[A-Za-z0-9_%#]+(~[A-Za-z0-9_]+)?>?$", ""},
	"^<[\\w\\/%$\\*\\?]+>$/":                     {"^<[A-Za-z0-9_/%$\\*\\?]+>$", ""},
	"^<[\\w\\/%$\\*]+$/":                         {"^<[A-Za-z0-9_/%$\\*]+$", ""},
	"^>?[\\w\\/]+#?@?\\/?!?&?>?\\$?\\??<?§?~?$/": {"^>?[A-Za-z0-9_/]+#?@?/?!?&?>?\\$?\\??<?§?~?$", ""},
	"^@/":                               {"^@", ""},
	"^BOOLC$/i":                         {"^[Bb][Oo][Oo][Ll][Cc]$", ""},
	"^PF\\d\\d?$/i":                     {"^[Pp][Ff][0-9][0-9]?$", ""},
	"^XSDBOOL$/i":                       {"^[Xx][Ss][Dd][Bb][Oo][Oo][Ll]$", ""},
	"^Y/":                               {"^Y", ""},
	"^Z/":                               {"^Z", ""},
	"^[%\\w]+$/":                        {"^[%A-Za-z0-9_]+$", ""},
	"^[&_!#\\*]?[\\w\\d\\*%\\$\\?#]+$/": {"^[&_!#\\*]?[A-Za-z0-9_0-9\\*%\\$\\?#]+$", ""},
	"^[&_!?]?\\*?\\w*(\\/\\w+\\/)?\\d*[a-zA-Z_%\\$][\\w\\*%\\$\\?#]*(~\\w+)?$/": {"^[&_!?]?\\*?[A-Za-z0-9_]*(/[A-Za-z0-9_]+/)?[0-9]*[a-zA-Z_%\\$][A-Za-z0-9_\\*%\\$\\?#]*(~[A-Za-z0-9_]+)?$", ""},
	"^[&_!]?\\*?\\w*(\\/\\w+\\/)?\\d*[a-zA-Z_%\\$][\\w\\*%\\$\\?#]*(~\\w+)?$/":  {"^[&_!]?\\*?[A-Za-z0-9_]*(/[A-Za-z0-9_]+/)?[0-9]*[a-zA-Z_%\\$][A-Za-z0-9_\\*%\\$\\?#]*(~[A-Za-z0-9_]+)?$", ""},
	"^[&_!]?\\*?\\w*(\\/\\w+\\/)?\\d*[a-zA-Z_%\\$][\\w\\*%\\$\\?]*(~\\w+)?$/":   {"^[&_!]?\\*?[A-Za-z0-9_]*(/[A-Za-z0-9_]+/)?[0-9]*[a-zA-Z_%\\$][A-Za-z0-9_\\*%\\$\\?]*(~[A-Za-z0-9_]+)?$", ""},
	"^[0-9]+$/":                {"^[0-9]+$", ""},
	"^[A-Z_]\\w*$/i":           {"^[A-Za-z_][A-Za-z0-9_]*$", ""},
	"^[\\/\\w\\d_%$\\*\\~]+$/": {"^[/A-Za-z0-9_0-9_%$\\*~]+$", ""},
	"^[\\/\\w]+$/":             {"^[/A-Za-z0-9_]+$", ""},
	"^[\\d]+$/":                {"^[0-9]+$", ""},
	"^[\\w$%\\^]{2}$/":         {"^[A-Za-z0-9_$%\\^]{2}$", ""},
	"^[\\w$%\\^~]{2}$/":        {"^[A-Za-z0-9_$%\\^~]{2}$", ""},
	"^[\\w$%]+$/":              {"^[A-Za-z0-9_$%]+$", ""},
	"^[\\w$&\\*%\\/]+$/":       {"^[A-Za-z0-9_$&\\*%/]+$", ""},
	"^[\\w%$\\$\\*]+$/":        {"^[A-Za-z0-9_%$\\$\\*]+$", ""},
	"^[\\w%\\$\\*]+$/":         {"^[A-Za-z0-9_%\\$\\*]+$", ""},
	"^[\\w%]+$/":               {"^[A-Za-z0-9_%]+$", ""},
	"^[\\w/$%&=]+$/":           {"^[A-Za-z0-9_/$%&=]+$", ""},
	"^[\\w\\*]{1,3}$/":         {"^[A-Za-z0-9_\\*]{1,3}$", ""},
	"^[\\w\\/%$\\*]+>$/":       {"^[A-Za-z0-9_/%$\\*]+>$", ""},
	"^[\\w\\/]+$/":             {"^[A-Za-z0-9_/]+$", ""},
	"^[\\w\\?\\/]+$/":          {"^[A-Za-z0-9_\\?/]+$", ""},
	"^[\\w\\d%]+$/":            {"^[A-Za-z0-9_0-9%]+$", ""},
	"^[\\w~\\/%$]+$/":          {"^[A-Za-z0-9_~/%$]+$", ""},
	"^[iweaxs]\\d\\d\\d$/i":    {"^[iIwWeEaAxXsS][0-9][0-9][0-9]$", ""},
	"^\\*/":                    {"^\\*", ""},
	"^\\*$/":                   {"^\\*$", ""},
	"^\\*?!?&?(\\/\\w+\\/)?[a-zA-Z_%$\\?][\\w%$\\$\\*]*$/": {"^\\*?!?&?(/[A-Za-z0-9_]+/)?[a-zA-Z_%$\\?][A-Za-z0-9_%$\\$\\*]*$", ""},
	"^\\*?(\\/\\w+\\/)?\\w+$/":                             {"^\\*?(/[A-Za-z0-9_]+/)?[A-Za-z0-9_]+$", ""},
	"^\\/?[\\d\\w]+$/":                                     {"^/?[0-9A-Za-z0-9_]+$", ""},
	"^\\/?[\\w\\d]+$/":                                     {"^/?[A-Za-z0-9_0-9]+$", ""},
	"^\\\\[\\w]+$/":                                        {"^\\\\[A-Za-z0-9_]+$", ""},
	"^\\d*$/":                                              {"^[0-9]*$", ""},
	"^\\d+$/":                                              {"^[0-9]+$", ""},
	"^\\d\\d\\d$/i":                                        {"^[0-9][0-9][0-9]$", ""},
	"^\\d\\d\\d\\d$/":                                      {"^[0-9][0-9][0-9][0-9]$", ""},
	"^\\s*$/":                                              {"^[\\x{0009}-\\x{000D}\\x{0020}\\x{00A0}\\x{1680}\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}\\x{FEFF}]*$", ""},
	"^\\w*(\\/\\w{3,}\\/)?\\w+$/":                          {"^[A-Za-z0-9_]*(/[A-Za-z0-9_]{3,}/)?[A-Za-z0-9_]+$", ""},
	"^\\w+$/":                                              {"^[A-Za-z0-9_]+$", ""},
	"^\\w+$/i":                                             {"^[A-Za-z0-9_]+$", ""},
	"^\\w+~$/":                                             {"^[A-Za-z0-9_]+~$", ""},
	"^\\w{3}$/":                                            {"^[A-Za-z0-9_]{3}$", ""},
	"^`.*`$/":                                              {"^`[^\\n\\r\\x{2028}\\x{2029}]*`$", ""},
	"^cast$/i":                                             {"^[Cc][Aa][Ss][Tt]$", ""},
	"^count\\(\\s*\\*\\s*\\)$/i":                           {"^[Cc][Oo][Uu][Nn][Tt]\\([\\x{0009}-\\x{000D}\\x{0020}\\x{00A0}\\x{1680}\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}\\x{FEFF}]*\\*[\\x{0009}-\\x{000D}\\x{0020}\\x{00A0}\\x{1680}\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}\\x{FEFF}]*\\)$", ""},
	"_DPC$/i":                                              {"_[Dd][Pp][Cc]$", ""},
	"_MPC$/i":                                              {"_[Mm][Pp][Cc]$", ""},
	"`/g":                                                  {"`", ""},
	"a.c/i":                                                {"[Aa][^\\n\\r\\x{2028}\\x{2029}][Cc]", ""},
	"test$/i":                                              {"[Tt][Ee][Ss][Tt]$", ""},
	"x/y/gi":                                               {"[Xx]/[Yy]", ""},
}

// asciiFold spells a non-u case-insensitive ASCII word as explicit pairs.
func asciiFold(word string) string {
	out := ""
	for i := 0; i < len(word); i++ {
		out += subsetLiteral(word[i], true)
	}
	return out
}

// Refused lists pinned literal patterns with no exact RE2 translation. The Go
// target builds; constructing one raises the runtime's unreviewed-regexp trap.
var Refused = map[string]string{
	// Downport.downportXmlVersion (unanchored backreference to the tag name).
	`<(UNICODE|ABAP_LANGU_VERSION)>([25])<\/\1>/`: "unanchored backreference",
	// Downport indentation: multiline ^ also follows \r, U+2028 and U+2029.
	`^/gm`: "multiline anchor over all four JS line terminators",
}
