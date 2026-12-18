if [ "$1" = "{{when}}" ]; then
    status=0
    {{command}} || status=$?
    if [ "$status" -ne 0 ]; then
        printf '%s failed with exit status %s; dpkg goes on\n' {{message}} "$status" >&2
    fi
fi
