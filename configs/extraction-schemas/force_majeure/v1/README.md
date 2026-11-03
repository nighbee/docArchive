# force_majeure v1 — каталог полей

Пакет промптов `configs/extraction-schemas/force_majeure/v1/` соответствует
активной схеме `seed/demo.sql` (name `force_majeure`, version 1).

## Поля

| Поле | Тип | Обязательное | Комментарий |
|------|-----|--------------|-------------|
| case_number | string | да | Номер дела в шапке |
| applicant | {name, bin} | да | Заявитель; БИН — 12 цифр `^[0-9]{12}$` |
| counterparty | {name, bin} | да | Контрагент; БИН — 12 цифр |
| contract_no | string | нет | Номер договора |
| contract_date | string (date) | нет | Формат `ГГГГ-ММ-ДД` |
| contract_subject | string | нет | Предмет договора |
| circumstance | string | нет | Обстоятельство (свободный текст) |
| outcome | enum | да | См. закрытый словарь ниже |

## Закрытые словари

`outcome`: `recognized` (признать форс-мажорными),
`rejected` (отказать в признании),
`not_considered` (оставить без рассмотрения),
`other` (иное).

Кью-фразы outcome: «признать форс-мажорными», «отказать в признании».

`doc_types` (classify): `contract`, `application`, `conclusion`,
`correspondence`, `other`.

## Пороги

Общий порог — 0.85 (`thresholds.yaml`), поле `outcome` — 0.9.
Ниже порога — задача на ревью; недостающие обязательные поля — тоже ревью.
