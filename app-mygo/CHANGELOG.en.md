# Changelog (English)

One section per version, titled `## <version>`. The GitHub release notes are made from this file and from `CHANGELOG.md`
(the Chinese text, which is also what the update window shows). Add the English section of a new version here when you
release it; without one the release notes are Chinese only.

## 0.5.2

The app itself is unchanged in this version; only the installers are different: macOS gets separate packages for Intel and Apple silicon, and Linux gets an AppImage.

- **Two macOS packages**: `servermaster-<version>-arm64.dmg` (M-series chips) and `servermaster-<version>-amd64.dmg` (Intel processors), instead of one universal dmg.
- **AppImage for Linux**: `ServerMaster-<version>-x86_64.AppImage`. It needs no installation: make it executable and run it. It needs the same system libraries as the deb package (libsecret, libayatana-appindicator3), and it cannot update itself: to update, download the new AppImage and replace the old file.

## 0.3.5

In this version the assistant can run commands in tmux terminals, tmux sessions are kept across tabs and restarts, the settings pages are reorganized, and several freezes after a click are fixed.

- **The assistant can run commands in tmux terminals**: with "keep the terminal session after a disconnect" on, the assistant also runs commands in those terminals and gets their output and exit codes. While the connection is down the command keeps running in tmux, and its result is read after the reconnect. If you are scrolled back, the assistant leaves the scrollback before it runs a command.
- **Install tmux automatically (optional)**: when the server has no tmux, opening a terminal first explains the situation in the terminal, in English and in the current interface language, and waits for your answer. Typing y installs it with the system's package manager (the installation shows in the terminal; type the sudo password if asked). Typing n, pressing Enter or Ctrl+C installs nothing and this time you get a plain terminal.
- **Keep the tmux connection when a tab is closed (optional)**: after you close a tab or quit the app, the session keeps running on the server. The next time you open a terminal of that server you can pick it from a list (it shows the running command, the directory and the time of the last activity) and attach to it, end sessions you no longer want, or start a new one. Only typing exit in the session really ends it.
- **Right-click menu in tmux terminals**: tmux takes over the mouse, so the right button used to have no local paste. Now it opens a menu at the pointer: "Paste" pastes the text on this computer's clipboard (several lines are pasted as a whole and not run line by line), and "tmux menu…" opens tmux's own right-click menu. The left button, selecting by dragging, the wheel and pasting by keyboard work as before.
- **Host cards are easier to use**: when you open a terminal, the assistant or the details, and when you resize the window, drag a divider, or a side panel appears or changes, the current host stays in the middle of the list. Opening from a card or a list row selects only that host. After you click "Reconnect", the card and the list row show "Reconnecting…" until the first check after the reconnect has finished.
- **The assistant panel can be resized**: with the assistant open in a terminal, drag the divider at its left to change the widths of the terminal and the assistant; double-click restores the default. The width is remembered.
- **Settings reorganized**: groups moved into "Appearance"; the proxy and the terminal became the new "Network" page; the "Host monitoring agent" moved into "Monitoring & alerts"; "History" was renamed "Command history"; the navigation on the left uses dividers instead of group names, and "About & Updates" is at the bottom.
- **AI assistant settings**: "Auto-approval" now comes after "Assistant behaviour"; the policy and the principle of the automatic redaction are explained in the text at the top of the page; "About redaction" and "Recent calls" are gone.
- **Fix: "Reconnect" froze the main window**: clicking "Reconnect" on the card of an offline host used to wait until the connection attempt in progress timed out, which could freeze the window for more than twenty seconds. It now reacts at once and interrupts the attempt in progress. When the connection pool cleans up idle connections in the background, a host that is still connecting no longer holds up the others.
- **Fix: the proxy settings froze**: when the keychain did not answer (for example a locked keyring), opening the proxy page in the settings, or saving or deleting a proxy, froze the whole window. The password is now read in the background, saving and deleting finish in the background, and the button shows "Saving…" while saving.

## 0.2.2

This version makes scrolling smoother with many hosts and fixes a few problems in the network tests and in multi-select.

- **Smoother scrolling**: with the 3-carrier lines on the cards turned on, scrolling a list of many hosts (20, for example) was jerky and sometimes paused for more than half a second. Reading the 3-carrier data is now dozens of times faster and scrolling no longer stutters.
- **Network tests keep their progress**: if you switch to another host or page while a test is running, the progress and the results already in are still there when you come back; the same host never runs two tests at the same time.
- **Streaming check**: Bilibili Hong Kong/Macau/Taiwan is no longer checked.
- **Fix**: the floating action bar at the bottom did not follow the liquid glass effect when several hosts were selected.

## 0.2.1

This version lets the SSH terminal recover by itself after the network breaks.

- **The terminal reconnects automatically**: after you switch Wi-Fi, switch between mobile data and Wi-Fi, or wake the computer from sleep, the terminal notices that the connection is gone (3 probes in a row without an answer, about 30 seconds) and reconnects in the same tab, trying for up to 5 minutes. The screen content is kept, the terminal marks when the connection broke and came back, and the bar below offers "Retry now". It checks at once when the network changes, when the app comes back to the foreground, and when typing gets no echo; when a phone moves from mobile data to Wi-Fi it switches to the new network directly.
- **Keep the terminal session (optional)**: once turned on in "Settings › Server operations › Terminal", a new terminal runs inside tmux on the server and, after a reconnect, attaches to the same session, so a running command is not interrupted. Closing the tab or quitting the app ends the session. If the server has no tmux the terminal opens as usual, a plain one.
- **Fix**: after the network was cut, the connection check could hang forever and stop both the terminal and the monitoring of that host.
