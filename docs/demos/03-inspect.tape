Output "03-inspect.webm"
Output "03-inspect.gif"

Set Shell "bash"
Set FontSize 14
Set Width 1280
Set Height 760
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Set Framerate 24

Hide
Type "export PS1='\[\e[36m\]$\[\e[0m\] ' && cd /tmp/fpm-demos/inspect && rm -rf crm-unpacked && clear"
Enter
Wait+Line@10s /\$$/
Show

Type "# A .fpm package is a self-contained ZIP archive"
Enter
Wait+Line@10s /\$$/
Sleep 500ms

Type "ls -lh crm-16.0.2.fpm"
Enter
Wait+Line@10s /\$$/
Sleep 1.5s

Type "# 1. Unpack and view the directory layout"
Enter
Wait+Line@10s /\$$/
Sleep 500ms

Type "unzip -q crm-16.0.2.fpm -d crm-unpacked && tree -L 2 crm-unpacked"
Enter
Wait+Line@20s /\$$/
Sleep 2.5s

Type "# 2. App metadata (hooks.py + commit SHA + checksum + icon + wheel target)"
Enter
Wait+Line@10s /\$$/
Sleep 500ms

Type "unzip -p crm-16.0.2.fpm app_metadata.json | jq ."
Enter
Wait+Line@15s /\$$/
Sleep 3s

Type "# 3. Pre-vendored Python 3.14 wheels (no PyPI needed on target bench)"
Enter
Wait+Line@10s /\$$/
Sleep 500ms

Type "unzip -p crm-16.0.2.fpm wheels/fpm-lock.txt | head -n 12"
Enter
Wait+Line@15s /\$$/
Sleep 2.5s

Type "# 4. Pre-compiled SPA frontend (no Node.js or yarn on target bench)"
Enter
Wait+Line@10s /\$$/
Sleep 500ms

Type "ls crm-unpacked/crm/public/frontend/assets/ | head -n 8"
Enter
Wait+Line@15s /\$$/
Sleep 3s
