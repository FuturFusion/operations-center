# Database schema

The diagrams show the tables of the global database and their foreign keys. All
members of an Operations Center cluster share this database.

The tables `clusters` and `servers` are part of both diagrams, since they connect
the inventory with the other tables. A diagram only shows a foreign key if it
contains both tables.

## Inventory tables

```{include} database-schema-diagram-inventory.md
```

## Other tables

```{include} database-schema-diagram-general.md
```

## Read the diagrams

A line between two tables is a foreign key. The label is the name of the column
with the foreign key.

The symbol at the start of the line shows how many rows can reference the same
row:

* `}o`: any number of rows.
* `|o`: at most one row, because the column is unique.

The symbol at the end of the line shows if the foreign key is optional:

* `||`: the column always references a row.
* `o|`: the column can be `NULL`.

The keys of a column are:

* `PK`: primary key.
* `FK`: foreign key.
* `UK`: part of a `UNIQUE` constraint, alone or together with other columns.

The type `ANY` marks a column without a declared type.

The diagrams do not show:

* the tables `schema` and `patches`, which record the applied schema updates and
  patches;
* the view `resources`, which combines the inventory tables;
* generated columns;
* foreign keys of a table to itself;
* the local database of each member.

## Update the diagrams

`go generate ./...` creates an empty database with the current schema and
generates the diagrams from it with
[mermerd](https://github.com/KarnerTh/mermerd). Do not edit
`doc/development/database-schema-diagram-*.md` by hand.

The tables of the entities in `generate-inventory.yaml` are the inventory
tables. A new inventory entity moves to the right diagram without further
changes.

Run `go generate ./...` after each change of the schema. `make lint` fails if
a diagram is outdated. See
[Schema updates](operations-center-clustering.md#schema-updates) for the rules
of a schema change.
