# OsmiaDB

English | [日本語](README.ja.md)

*Pronounced /ˈɑːzmiə ˌdiːˈbiː/.*

**Your database and your message queue, in one transaction.**

Save data and send events in the same commit. You do not need an outbox, a CDC pipeline, or a separate message broker.

Usually, the database and the message broker are separate systems. If your application saves data and then publishes an event, a crash between the two steps can lose the event, or send an event for data that was never saved. Teams prevent this with an outbox table and a relay or CDC pipeline. In OsmiaDB, events are part of the transaction. If the transaction rolls back, its events are discarded. If it commits, its events are stored and will be delivered, even if no consumer is online.

Because your data and your events live in one database, OsmiaDB can draw one tenant boundary through both. This makes OsmiaDB multi-tenant native. A transaction for one tenant reads and writes only that tenant's rows and events. Events are delivered fairly between tenants, so a busy tenant does not hold up the others.

> [!WARNING]
> OsmiaDB has no stable release yet. Until the first stable release, the design, the SQL, and the APIs can change.

## Features

### Data and events in one transaction

* **Process each event exactly once.** Mark an event as done in the same transaction that updates your data.
* **Retries and dead letters built in.** Failed events are retried with backoff. Events that keep failing go to a dead letter queue, where you can inspect them with SQL and send them again.
* **Timers.** Schedule an event for later, such as a payment deadline, and cancel it if it is no longer needed.

### Tenants are built in

* **Isolation that you cannot forget.** Declare the tenant column once. A transaction for a tenant can only read and write that tenant's data. Access to all tenants at once needs a separate privilege. An access token can be bound to one tenant.
* **Fairness between tenants.** You can limit how many events of one tenant are processed at the same time, and how much storage one tenant uses.
* **Per-tenant numbering and constraints.** Auto-increment numbers start from 1 for each tenant, so invoice numbers look natural to each customer. Unique constraints apply within each tenant.
* **Tenant operations in one statement.** Delete everything about a tenant, including their events. Replay the events of one tenant to rebuild their data. See queue lag and failures for each tenant.
* **No per-tenant setup.** Adding a tenant needs no new tables, queues, or workers. Idle tenants cost nothing, so millions of tenants are fine.

### Easy to run

* **Safe client retries.** Retry a request after a network error without doing it twice.
* **One binary, no configuration.** Continuous backups to S3-compatible storage.

## Example

Declare the tenant column once.

```sql
CREATE TABLE invoices (
  tenant_id STRING,
  id        INT64 AUTO_INCREMENT,   -- starts from 1 for each tenant
  status    STRING,
  PRIMARY KEY (id)
) TENANT BY tenant_id;

CREATE STREAM payment_events;
CREATE STREAM domain_events;
CREATE CONSUMER invoice_updater ON payment_events (filter = 'payment.succeeded');
```

A worker receives a `payment.succeeded` event for a tenant. It marks the invoice as paid, sends `invoice.paid`, and marks the received event as done. All three happen together, or none of them do. The transaction cannot touch the data of any other tenant.

```sql
BEGIN FOR TENANT 'tenant_42';
  UPDATE invoices SET status = 'PAID' WHERE id = 7;
  EMIT INTO domain_events TYPE 'invoice.paid' PAYLOAD ?;
  ACK ?;  -- the received payment.succeeded event
COMMIT;
```

When the customer leaves, delete everything about them.

```sql
PURGE TENANT 'tenant_42';
```

## Scope

OsmiaDB is a database for OLTP workloads. The target is up to a few hundred GB of data per instance and thousands of writes per second.

OsmiaDB is not compatible with PostgreSQL or MySQL clients. You connect with gRPC or HTTP/JSON.

## Documentation

* [Design documents](docs/README.md): the specification and the design.
* [Roadmap](docs/roadmap.ja.md)

## Contributing

OsmiaDB is not ready for code contributions yet. Questions and feedback on the design are welcome in [GitHub Issues](https://github.com/osmiadb/osmia/issues). The rules for issues are in [CONTRIBUTING.md](CONTRIBUTING.md).

## Name

Osmia is a genus of bees that build their nests as a row of cells in a tube, with a wall between each cell.

## License

OsmiaDB is licensed under the [Apache License 2.0](LICENSE).
