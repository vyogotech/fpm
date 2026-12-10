Output "02-package.webm"
Output "02-package.gif"

Set Shell "bash"
Set FontSize 14
Set Width 1280
Set Height 760
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Set Framerate 24

Hide
Type "podman exec -it fpm-pkg-bench bash"
Enter
Sleep 1s
Type "export PS1='\[\e[36m\]pkg$\[\e[0m\] ' && cd /work && rm -rf dist && clear"
Enter
Wait+Line@15s /pkg\$$/
Show

Type "# 1. Standard Frappe app checkout (hooks.py + pyproject.toml)"
Enter
Wait+Line@10s /pkg\$$/
Sleep 500ms

Type "ls -la print_designer/"
Enter
Wait+Line@10s /pkg\$$/
Sleep 1.5s

Type "# 2. Build an immutable .fpm package (compiles assets + bundles Python 3.14 wheels)"
Enter
Wait+Line@10s /pkg\$$/
Sleep 500ms

Type "fpm package ./print_designer --version 1.6.7 --org frappe --python-version 3.14 --bench-path /home/frappe/frappe-bench --output-path ./dist --skip-local-install --overwrite"
Enter
Wait+Line@180s /pkg\$$/
Sleep 2.5s

Type "# 3. Resulting immutable package"
Enter
Wait+Line@10s /pkg\$$/
Sleep 500ms

Type "ls -lh ./dist/"
Enter
Wait+Line@10s /pkg\$$/
Sleep 3s
