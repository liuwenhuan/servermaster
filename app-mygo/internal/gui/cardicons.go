package gui

// The pictures in front of the four figures of a card.
var (
	iCpu  = icon(`<rect x="4.5" y="4.5" width="7" height="7" rx="1.2"/><rect x="6.8" y="6.8" width="2.4" height="2.4"/><path d="M6 2v2.5M10 2v2.5M6 11.5V14M10 11.5V14M2 6h2.5M2 10h2.5M11.5 6H14M11.5 10H14"/>`, ``)
	iMem  = icon(`<rect x="2" y="4.5" width="12" height="6" rx="1"/><path d="M4.5 10.5V13M8 10.5V13M11.5 10.5V13M4.5 7v1.5M8 7v1.5M11.5 7v1.5"/>`, ``)
	iDisk = icon(`<rect x="2.3" y="2.5" width="11.4" height="4.6" rx="1.4"/><rect x="2.3" y="8.9" width="11.4" height="4.6" rx="1.4"/><path d="M4.8 4.8h.01M4.8 11.2h.01" stroke-width="2"/>`, ``)
	iNet  = icon(`<path d="M5 13.5V3M5 3 2.8 5.2M5 3l2.2 2.2M11 2.5V13M11 13l-2.2-2.2M11 13l2.2-2.2"/>`, ``)
)
