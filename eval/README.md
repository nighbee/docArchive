# Golden set — управление качеством извлечения

`eval/golden/v1/` — эталонный набор документов с двойной разметкой для
регрессионного контроля LLM-экстракции (`eval/cmd/evalrunner`).

## Срезы (slices)

| Срез | Доля | Назначение |
|---|---|---|
| clean | ~50% | Чистые сканы 300 DPI, порог accuracy ≥ 0.97 |
| noisy | ~30% | Перекос/шум/печати, порог accuracy ≥ 0.85 |
| handwritten | ~10% | Рукописные пометки, порог accuracy ≥ 0.70 |
| edge | ~10% | Пустые/перевёрнутые/дубликаты, must-not-crash |

Каждый документ: `scan.pdf` + `labels.json` (поля схемы, page_no, quote).
Имена: `<slice>-<nnn>/` (например `clean-001/`).

## Двойная разметка (double-label)

1. Два независимых разметчика заполняют `labels.json` по схеме
   `configs/schemas/case.yaml`.
2. Расхождения → арбитраж третьим (старший оператор), итог в `labels.json`,
   протокол в `labels.arbitration.md`.
3. Inter-annotator agreement (Cohen κ) ≥ 0.85, иначе срез переразмечается.

## Версионирование

- `v1`, `v2`, … — неизменяемые каталоги; правки только новой версией.
- `VERSIONS.md` рядом: дата, состав срезов, κ, кто размечал.
- Бейзлайн-отчёт `reports/eval-baseline.json` обновляется только вместе
  с новой версией golden set (тем же коммитом).

## Доступ

- Golden set содержит реальные ПДн → **только on-prem**, в git не коммитить
  сканы (только `VERSIONS.md` + скрипт `tools/synthdoc` для синтетики).
- Доступ: ML-инженер + тимлид; выдача через sealed-архив, учёт в журнале.
- CI (`--fail-on-regression`) сравнивает с бейзлайном и падает при
  просадке accuracy — см. `eval/cmd/evalrunner/main.go`.

## Добавление документов

1. Положить скан в `golden/vNEXT/<slice>-<nnn>/scan.pdf`.
2. Сгенерировать черновик: `go run ./tools/synthdoc --out labels.json`.
3. Два прохода разметки + арбитраж → финальный `labels.json`.
4. Обновить отчёт: `go run ./eval/cmd/evalrunner --golden eval/golden/vNEXT ...`.
