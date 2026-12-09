# logs

Merges several log files into one stream, level-colored. Always active.

Auto-found when `sources` is not set: `/var/log/syslog` (or `/var/log/messages`), Laravel
(`/var/www/*/storage/logs/laravel.log`, one level deeper too, `/srv/*/…`) and WordPress
(`/var/www/*/wp-content/debug.log`).

```yaml
modules:
  logs:
    sources:
      - auto                                  # everything detected
      - /var/www/app/storage/logs/laravel.log
      - nginx.error                           # another module's detected path
```

A reference `<module>.<key>` resolves against that module's `Detection.Details` (`nginx.error`
finds `error_log`). Unreadable files produce a `Warn` status with a hint (for example
"add the user to the adm group"); readable ones keep working.

Levels are guessed from the text: Laravel/Monolog `channel.LEVEL:`, otherwise the earliest word
such as `error`, `warning`, `info`, `debug`.
