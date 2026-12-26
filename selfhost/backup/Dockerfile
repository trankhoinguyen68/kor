# Sao lưu và canh chừng. pg_dump phải cùng đời với PostgreSQL trong docker-compose.yml.
FROM postgres:16-alpine
RUN apk add --no-cache curl rclone tzdata
COPY *.sh /app/
RUN chmod +x /app/*.sh && ln -s /app/backup.sh /usr/local/bin/backup
ENTRYPOINT []
CMD ["backup", "loop"]
