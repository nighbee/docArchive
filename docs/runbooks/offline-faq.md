# Offline FAQ (закрытый контур)

Симптом → диагноз → одна команда.

## Рассинхрон часов (JWT invalid)

```
timedatectl | grep "System clock"   # расхождение > 1 с → чинить NTP, затем рестарт api
```

## Диск полон (413 / PG read-only)

```
df -h /var/lib/docker; docker compose logs postgres | tail -20
# Чистка: exports/* старше 7d, tmp/*; расширить том (см. scale.md)
```

## GPU OOM (vLLM crash)

```
docker logs vllm 2>&1 | grep -i "out of memory"
# Значения: 14B fp16 ≈ 28 ГБ > 24 ГБ L4 → --quantization awq + eval-гейт (см. scale.md)
```

## "Image pull failed" в air-gap

```
grep -r ImagePullPolicy deploy/k3s/helm/docarchive/values*.yaml  # должен быть IfNotPresent
scripts/registry-load.sh --dir ./images --k3s   # повторный импорт в containerd
```

## Сертификат истёк / < 30 дней

```
echo | openssl s_client -connect localhost:443 2>/dev/null | openssl x509 -noout -dates
# Выпустить новый, положить в tls/, рестарт proxy; проверить healthcheck.sh
```

Финал любого фикса: `scripts/healthcheck.sh --host https://<host>` — все `OK`.
