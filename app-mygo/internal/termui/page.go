package termui

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// The terminal page: xterm.js 5.5.0 and its fit addon 0.10.0 (MIT, web/LICENSE-xterm.txt), inlined into one document.

//go:embed web/xterm.js
var xtermJS string

//go:embed web/addon-fit.js
var fitJS string

//go:embed web/xterm.css
var xtermCSS string

// PageConfig is what the page is made with; colors are CSS colors.
type PageConfig struct {
	ID         string
	Background string
	Foreground string
	Cursor     string
	// Palette holds the 16 ANSI colors; an empty entry keeps xterm's own.
	Palette    [16]string
	FontFamily string
	FontSize   float32
}

var paletteNames = [16]string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
	"brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite"}

// ThemeJSON is the xterm theme object of cfg.
func ThemeJSON(cfg PageConfig) string {
	m := map[string]string{"background": cfg.Background, "foreground": cfg.Foreground, "cursor": cfg.Cursor,
		"cursorAccent": cfg.Background, "selectionBackground": "rgba(120,160,255,0.35)"}
	for i, c := range cfg.Palette {
		if c != "" {
			m[paletteNames[i]] = c
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// Page is the HTML document of a terminal.
func BuildPage(cfg PageConfig) string {
	if cfg.FontSize <= 0 {
		cfg.FontSize = 13
	}
	if cfg.FontFamily == "" {
		cfg.FontFamily = "monospace"
	}
	fam, _ := json.Marshal(CSSFamily(cfg.FontFamily))
	id, _ := json.Marshal(cfg.ID)
	size := strings.TrimRight(strings.TrimRight(jsFloat(cfg.FontSize), "0"), ".")
	bg := cfg.Background
	if bg == "" {
		bg = "#000"
	}
	r := strings.NewReplacer("{{CSS}}", xtermCSS, "{{XTERM}}", xtermJS, "{{FIT}}", fitJS, "{{BG}}", bg,
		"{{ID}}", string(id), "{{FAMILY}}", string(fam), "{{SIZE}}", size, "{{THEME}}", ThemeJSON(cfg), "{{BOOT}}", bootJS)
	return r.Replace(pageTemplate)
}

// CSSFamily turns the app's comma-separated family list ("JetBrains Mono, monospace") into a CSS font-family: names with
// spaces quoted, and the CJK fallbacks of Android appended so Chinese output has glyphs.
func CSSFamily(list string) string {
	var out []string
	for _, f := range strings.Split(list, ",") {
		f = strings.Trim(strings.TrimSpace(f), `"'`)
		if f == "" {
			continue
		}
		switch f {
		case "monospace", "serif", "sans-serif":
			out = append(out, f)
		default:
			out = append(out, `"`+f+`"`)
		}
	}
	out = append(out, `"Noto Sans Mono CJK SC"`, `"Noto Sans CJK SC"`, `"Droid Sans Fallback"`, "monospace")
	return strings.Join(out, ", ")
}

func jsFloat(f float32) string {
	b, _ := json.Marshal(f)
	return string(b)
}

const pageTemplate = `<!doctype html>
<html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, minimum-scale=1, user-scalable=no">
<style>{{CSS}}
html,body{margin:0;height:100%;background:{{BG}};overflow:hidden;overscroll-behavior:none;-webkit-text-size-adjust:100%;-webkit-tap-highlight-color:transparent}
#t{position:fixed;left:0;top:0;right:0;bottom:0;padding:2px 3px;box-sizing:border-box}
.xterm .xterm-viewport{background-color:transparent!important}
</style></head>
<body><div id="t"></div>
<script>{{XTERM}}</script>
<script>{{FIT}}</script>
<script>var __cfg={id:{{ID}},family:{{FAMILY}},size:{{SIZE}},theme:{{THEME}}};{{BOOT}}</script>
</body></html>`

// bootJS makes the terminal and the functions Go calls through Eval (the __t object).
const bootJS = `
(function(){
  var el=document.getElementById('t');
  var term=new Terminal({scrollback:10000,fontFamily:__cfg.family,fontSize:__cfg.size,theme:__cfg.theme,
    cursorBlink:true,allowProposedApi:true,macOptionIsMeta:true,smoothScrollDuration:0});
  var fit=new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open(el);
  function doFit(){try{fit.fit();}catch(e){}}
  doFit();
  var calls=[],busy=false,hasBridge=function(){return window.mygo&&window.mygo.call;};
  function pump(){
    if(busy||!calls.length||!hasBridge())return;
    busy=true;
    var c=calls.shift();
    var merged=c;
    // typed text queued behind a call goes in one: the page sends one call at a time so the keys keep their order
    while(calls.length&&calls[0][0]==='TermBridge.Input'&&merged[0]==='TermBridge.Input'){merged=['TermBridge.Input',merged[1]+calls.shift()[1]];}
    var args=[__cfg.id].concat(merged.slice(1));
    window.mygo.call.apply(window.mygo,[merged[0]].concat(args)).then(function(){busy=false;pump();},function(){busy=false;pump();});
  }
  function send(name){calls.push([name].concat([].slice.call(arguments,1)));pump();}
  function sendInput(d){
    var last=calls[calls.length-1];
    if(last&&last[0]==='TermBridge.Input'){last[1]+=d;}else{calls.push(['TermBridge.Input',d]);}
    pump();
  }
  term.onData(sendInput);
  term.onBinary(function(d){sendInput(d);});
  term.onResize(function(s){send('TermBridge.Resize',s.cols,s.rows);});
  term.onTitleChange(function(t){send('TermBridge.Title',t);});
  var selT=0;
  term.onSelectionChange(function(){clearTimeout(selT);selT=setTimeout(function(){send('TermBridge.Selection',term.getSelection());},150);});
  term.registerLinkProvider({provideLinks:function(y,cb){
    var line=term.buffer.active.getLine(y-1);if(!line){cb(undefined);return;}
    var text=line.translateToString(true),re=/https?:\/\/[^\s<>"'\x60]+/g,m,out=[];
    while((m=re.exec(text))){(function(u,x){out.push({range:{start:{x:x+1,y:y},end:{x:x+u.length,y:y}},text:u,activate:function(){send('TermBridge.Link',u);}});})(m[0].replace(/[.,;:)\]]+$/,''),m.index);}
    cb(out.length?out:undefined);}});
  var ro=new ResizeObserver(function(){doFit();});ro.observe(el);
  window.addEventListener('resize',doFit);
  window.__t={
    w:function(b){var s=atob(b),a=new Uint8Array(s.length);for(var i=0;i<s.length;i++)a[i]=s.charCodeAt(i);term.write(a);},
    font:function(f,s){term.options.fontFamily=f;term.options.fontSize=s;doFit();},
    theme:function(t){term.options.theme=t;},
    paste:function(t){term.paste(t);},
    focus:function(){term.focus();},
    term:term
  };
  // Ready goes once the bridge exists; it carries the first grid.
  (function ready(){
    if(!hasBridge()){setTimeout(ready,50);return;}
    doFit();
    window.mygo.call('TermBridge.Ready',__cfg.id,term.cols,term.rows).then(function(){pump();});
  })();
})();
`
