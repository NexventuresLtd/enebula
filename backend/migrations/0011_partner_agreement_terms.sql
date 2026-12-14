-- 0011_partner_agreement_terms: what property registration needs beyond 0001.
--
--   * organizations.city: the partner's city (legacy "property" had one).
--   * partner_agreements.model: how the partner is paid:
--       revenue_share  a share (revenue_share_bps) of what the customer paid
--       host_fee       a fixed fee per session (host_fee_per_session)
--       hybrid         both
--     plus the energy reimbursement (buy_per_kwh) in every model.
--   * partner_agreements.vat_bps: VAT on the energy the partner buys from the
--     utility (legacy property.vat_rate; the reimbursement is buy x (1 + VAT)).
--     The VAT the customer pays is tariff_versions.vat_bps, not this.
--   * partner_agreements.station_id: an agreement for one station of the
--     organization; it wins over the organization-wide one. The composite
--     foreign key makes sure the station belongs to the same organization.
--   * connectors.max_power_kw: optional nameplate power of one connector
--     (chargers.rated_kw is the whole unit).

-- +goose Up

ALTER TABLE organizations ADD COLUMN city text NOT NULL DEFAULT '';

ALTER TABLE stations ADD CONSTRAINT stations_id_organization_id_key UNIQUE (id, organization_id);

ALTER TABLE partner_agreements
    ADD COLUMN station_id uuid,
    ADD COLUMN model text NOT NULL DEFAULT 'revenue_share'
        CONSTRAINT partner_agreements_model_valid CHECK (model IN ('revenue_share', 'host_fee', 'hybrid')),
    ADD COLUMN vat_bps integer NOT NULL DEFAULT 1800
        CONSTRAINT partner_agreements_vat_bps_range CHECK (vat_bps BETWEEN 0 AND 10000),
    ADD CONSTRAINT partner_agreements_station_same_org_fkey
        FOREIGN KEY (station_id, organization_id) REFERENCES stations (id, organization_id) ON DELETE RESTRICT;
CREATE INDEX partner_agreements_station_id_idx ON partner_agreements (station_id, valid_from DESC)
    WHERE station_id IS NOT NULL;

ALTER TABLE connectors ADD COLUMN max_power_kw numeric(7, 2)
    CONSTRAINT connectors_max_power_kw_positive CHECK (max_power_kw IS NULL OR max_power_kw > 0);

-- +goose Down

ALTER TABLE connectors DROP COLUMN IF EXISTS max_power_kw;
DROP INDEX IF EXISTS partner_agreements_station_id_idx;
ALTER TABLE partner_agreements
    DROP CONSTRAINT IF EXISTS partner_agreements_station_same_org_fkey,
    DROP COLUMN IF EXISTS vat_bps,
    DROP COLUMN IF EXISTS model,
    DROP COLUMN IF EXISTS station_id;
ALTER TABLE stations DROP CONSTRAINT IF EXISTS stations_id_organization_id_key;
ALTER TABLE organizations DROP COLUMN IF EXISTS city;
