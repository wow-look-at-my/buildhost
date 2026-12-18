if [ "$1" = "remove" ] && command -v systemctl >/dev/null 2>&1; then
    systemctl --global disable gmux.service >/dev/null 2>&1 || true
fi
