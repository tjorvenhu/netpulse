-- Throughput endpoints as targets (docs/architecture/throughput.md).
--
-- A throughput endpoint is a netpulse-server process with the role
-- throughput. In the registry it is a target of the new category
-- 'throughput': an anchor, named by host name, port 443, approval basis
-- own_infrastructure. The registry enforces those rules; the database only
-- learns the category.
ALTER TABLE targets DROP CONSTRAINT targets_category_check;
ALTER TABLE targets ADD CONSTRAINT targets_category_check CHECK (category IN (
  'dns_resolver','dns_root','dns_tld','dns_authoritative','cloud','cdn','ixp','isp',
  'service','anchor','ntp','reference','test','throughput'));
