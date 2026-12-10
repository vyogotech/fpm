Output "01-install.webm"
Output "01-install.gif"

Set Shell "bash"
Set FontSize 14
Set Width 1280
Set Height 760
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Set Framerate 24

Hide
Type "podman exec -it fpm-demo-bench bash"
Enter
Sleep 1s
Type "export PS1='\[\e[36m\]bench$\[\e[0m\] ' && cd /home/frappe/frappe-bench && clear"
Enter
Wait+Line@15s /bench\$$/
Show

Type "# 1. Install the FPM CLI"
Enter
Wait+Line@10s /bench\$$/
Sleep 500ms

Type "curl -fsSL https://raw.githubusercontent.com/vyogotech/fpm/main/install.sh | bash"
Enter
Wait+Line@60s /bench\$$/
Sleep 1.5s

Type "fpm --version"
Enter
Wait+Line@10s /bench\$$/
Sleep 1s

Type "# 2. Add Vyogo's hosted FPM repository"
Enter
Wait+Line@10s /bench\$$/
Sleep 500ms

Type "fpm repo add vyogo https://fpm.vyogo.tech --priority 1"
Enter
Wait+Line@15s /bench\$$/

Type "fpm repo default vyogo"
Enter
Wait+Line@15s /bench\$$/
Sleep 1s

Type "# 3. Search prebuilt Frappe packages"
Enter
Wait+Line@10s /bench\$$/
Sleep 500ms

Type "fpm search frappe --remote"
Enter
Wait+Line@30s /bench\$$/
Sleep 2.5s

Type "# 4. Install Frappe WhatsApp onto dev.localhost (offline wheels, no git)"
Enter
Wait+Line@10s /bench\$$/
Sleep 500ms

Type "fpm install frappe/whatsapp --bench-path /home/frappe/frappe-bench --site dev.localhost"
Enter
Wait+Line@180s /bench\$$/
Sleep 2.5s

Type "# 5. Verify installed apps"
Enter
Wait+Line@10s /bench\$$/
Sleep 500ms

Type "bench --site dev.localhost list-apps"
Enter
Wait+Line@30s /bench\$$/
Sleep 3s
