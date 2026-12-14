# 03 - Rwanda regulatory report

Phase 0 report. Research date: 2026-12-14. **This is engineering research, not legal or tax advice.** Counsel, the
accountant and the regulators must confirm everything that matters before launch.

## How to read this report

Every claim carries a source tag `[S#]` that maps to a URL in the list below. Each claim is labelled:

- **confirmed** - the official document's text was read for this report (a PDF downloaded and read, or the regulator's
  own web page);
- **reported** - stated only by a law-firm note, news item or tracker; not checked against the official text;
- **unverified** - could not be confirmed from any source I could read; do not rely on it.

No article number, fee or deadline appears here unless a source states it. Where two sources disagree, both are given.
PDFs were downloaded and read as text. Web pages were read through a fetch tool that returns an extract of the page, so
quoted wording and article numbers are as the extract gives them; open the URL to see the page itself.

## Sources

| Tag | Source and URL | How it was read |
|---|---|---|
| S1 | RURA, Regulations No 011/ENERGY/RURA/2026 of 29/06/2026 governing electric vehicle charging infrastructure and battery swapping stations. https://www.rura.rw/fileadmin/user_upload/RURA/Documents/Sectors/Energy/Regulatory_Instruments/Energy_Regulations_and_Guidelines/Regulations_Governing_Electric_Vehicle_charging_Infrastructures_in_Rwanda.pdf | PDF downloaded, full text read |
| S2 | RURA, Public Notice, Electricity End-User Tariff, effective 1 October 2025. https://www.rura.rw/fileadmin/user_upload/RURA/Documents/Tariffs/Public_Notice_on_Electricity_End_User_Tariff__October_2025_.pdf (listed at https://www.rura.rw/publications/tariffs) | PDF downloaded, full text read |
| S3 | NCSA Data Protection and Privacy Office, law text, Articles 1 to 3. https://dpo.gov.rw/dpp-law/general-provisions | page read (only Chapter I is published there) |
| S4 | NCSA DPO FAQ, regulator and registration. https://dpo.gov.rw/faqs/organizations/regulator-and-registration | page read |
| S5 | NCSA DPO FAQ, compliance in practice. https://dpo.gov.rw/faqs/organizations/compliance-in-practice | page read |
| S6 | NCSA DPO FAQ, rights of individuals. https://dpo.gov.rw/faqs/individuals/rights | page read |
| S7 | NCSA DPO services pages: https://dpo.gov.rw/services/report-a-data-breach , https://dpo.gov.rw/services/authorization-to-store-outside-rwanda , https://dpo.gov.rw/services/data-controller-certificate , https://dpo.gov.rw/compliance-tools/incident-and-complaint-management | pages read (they link forms; they give contacts, not rules) |
| S8 | DLA Piper, Data Protection laws of the world, Rwanda. https://www.dlapiperdataprotection.com/?c=RW&t=law | page read; secondary |
| S9 | DLA Piper Africa, deadline note (21 Sep 2023). https://www.dlapiperafrica.com/en/rwanda/insights/2023/deadline-for-mandatory-data-controller-set-to-expire-15-October.html | page read; secondary |
| S10 | Hogan Lovells, Key features of the new Rwandan data protection law. https://hoganlovells.com/en/publications/key-features-of-the-new-rwandan-data-protection-law (redirects to hlc.com) | page read; secondary |
| S11 | RRA, VAT leaflet (2025). https://www.rra.gov.rw/fileadmin/user_upload/VAT__EN_2025.pdf | PDF downloaded, text read |
| S12 | Law Nº 009/2025 of 27/05/2025 amending Law Nº 049/2023 of 05/09/2023 establishing value added tax (Official Gazette Special of 29/05/2025). https://www.rra.gov.rw/fileadmin/user_upload/Law_amending_the_2023_VAT_law___May_2025.pdf | PDF downloaded, relevant article read |
| S13 | RRA, About EBM. https://www.rra.gov.rw/en/about-ebm | page read |
| S14 | LookupTax, EBM electronic invoicing system, Rwanda. https://www.lookuptax.com/docs/einvoicing/ebm-electronic-invoicing-system-rwanda | page read; secondary |
| S15 | LookupTax, Ministerial Order 006/26/10/TC. https://lookuptax.com/tax-changes/rwanda/ministerial-order-006-26-einvoicing | page read; secondary |
| S16 | RSB, public review notice (comments 27/02/2025 to 27/04/2025). https://www.rsb.gov.rw/standards/draft-standards-for-public-review/public-review-notice-50 | page read |
| S17 | RSB, public review notice (comments 02/07/2026 to 02/09/2026). https://www.rsb.gov.rw/updates/news-detail/public-review-notice-557d5ec6544a06e37a99206f1ef6c98c | page read |
| S18 | RSB, legal metrology. https://www.rsb.gov.rw/services/metrology/metrology-laboratories/legal-metrology | page read |
| S19 | BNR, Regulation governing electronic money issuers (Official Gazette n° 38 Bis of 19/09/2022). https://www.bnr.rw/documents/Reg_governing_Emoney_issuers_2022.pdf | PDF downloaded, definitions and Article 3 read |
| S20 | BNR, Law No 061/2021 of 14/10/2021 governing the payment system (Official Gazette n° 41 Bis of 01/11/2021). https://www.bnr.rw/documents/Law_governing_the_Payment_system_2021.pdf | PDF downloaded; title page, contents and the licensing references read only |
| S21 | Official Gazette Special of 15/10/2021 carrying Law N° 058/2021. https://archive.gazettes.africa/archive/rw/2021/rw-government-gazette-dated-2021-10-15-no-special.pdf | **could not be opened** (HTTP 401; Gazettes.Africa has since closed). Cited only as the location search results give for the gazette. |

## 1. Personal data: Law N° 058/2021 and the NCSA

### 1.1 What the law is

| Claim | Status | Source |
|---|---|---|
| The law is Law N° 058/2021 of 13/10/2021 on the protection of personal data and privacy; it took effect on publication, 15 October 2021 | reported | S8, S9; gazette location S21 |
| It applies to controllers, processors and third parties established or resident in Rwanda, and also to those that are neither established nor resident but process the personal data of data subjects located in Rwanda (Article 2) | confirmed | S3 |
| "Personal data" is any information relating to an identified or identifiable natural person, with a name, identification number, location data or online identifier as examples. "Sensitive personal data" includes race, health, criminal and medical records, social origin, religious or philosophical beliefs, political opinion, genetic or biometric information, sexual life and family details (Article 3) | confirmed | S3 |
| Consent must be freely given, specific, informed and unambiguous (Article 3) | confirmed | S3 |
| The supervisory authority is the National Cyber Security Authority (NCSA), whose Data Protection and Privacy Office (DPO) runs registration, authorizations, complaints and breach intake | confirmed | S4, S7 |
| The NCSA's powers are in Article 28 and include issuing registration certificates and imposing administrative sanctions | confirmed | S4 |
| Existing controllers and processors had until 15 October 2023 to comply (Hogan Lovells says 14 October 2023); new ones must comply immediately | reported | S9, S10 |

### 1.2 Obligations that apply to Enebula

| Obligation | Detail | Status | Source |
|---|---|---|---|
| Register with the NCSA | "Anyone who intends to be a data controller or a data processor must register with the supervisory authority" (Article 29). Certificate issued within 30 working days of a complete application; renewal may be applied for within 45 working days before expiry. Forms and contacts: registration@dpo.gov.rw, +250 782 847 756, toll-free 9080. The validity period is not stated on the NCSA pages; DLA Piper says the regulation setting it (Article 31) is not yet adopted | confirmed (rule, timing); reported (validity gap) | S4, S7, S8 |
| Registration fee | none stated anywhere I could read | unverified | S4 |
| Records of processing | an "Inventory of Processing Activities" is listed as required documentation (Article 17); a data protection policy (Articles 42, 46, 47) | confirmed (that the NCSA lists them) | S5 |
| Data protection officer | the NCSA lists "failure to designate a personal data protection officer" as administrative misconduct. Hogan Lovells says a DPO is required where core activities involve large-scale regular monitoring or large-scale sensitive data; the exact trigger for a small operator is not confirmed | confirmed (misconduct list); reported (trigger) | S5, S10 |
| Breach response | a breach response and notification procedure and a breach register (Articles 43, 44), notice to data subjects (Article 45). **48 hours** from awareness to notify the NCSA (processor to controller within 48 hours as well) is reported by three secondary sources and is **not stated on the NCSA pages I could read**. No deadline for notifying data subjects is set. Report to databreach@dpo.gov.rw or the form on the DPO site | confirmed (articles, channel); reported (48 h) | S5, S7, S8, S9, S10 |
| Transfer outside Rwanda | allowed only with the supervisory authority's authorization and the other conditions of Articles 48 and 49; the DPO site offers "Authorization to Transfer Outside Rwanda" | confirmed | S5, S7 |
| Storage outside Rwanda | personal data may be stored outside Rwanda only with a valid authorization from the supervisory authority (named with Article 50 in the NCSA FAQ); the DPO site offers "Authorization to Store Outside Rwanda" | confirmed | S4, S5, S7 |
| Retention | personal data is kept "until the purposes of the processing of personal data are fulfilled"; exceptions are in Article 52 | confirmed | S5 |
| Penalties | administrative fines of RWF 2,000,000 to 5,000,000, or 1 % of the previous year's turnover for a corporate body (cited to Article 53); criminal fines up to 5 % of annual turnover, imprisonment up to 10 years, closure; cancellation of the registration certificate. DLA Piper reads Article 53 with "or"; the basis of the turnover (Rwandan or global) is unclear | reported | S8, S10 |

### 1.3 Rights of individuals the product must honor

Per the NCSA's own FAQ [S6, confirmed]: to be informed at collection; to know whether data is held and receive a copy
(free, answer within **30 days**); to know of transfers abroad (30 days); rectification (answer within 30 days);
objection, including to direct marketing and related profiling; restriction; portability (30 days); erasure (when the
data is no longer needed, on objection without overriding grounds, on unlawful processing, or on withdrawal of consent
with no other basis); not to be subject to decisions based solely on automated processing; to designate an heir;
representation of persons under 16 or unable to act; and an appeal to the DPO within 30 days of a response.

### 1.4 What this means for Enebula Charge

- **Enebula is a data controller** and must register. Hotel partners receive only masked phone numbers (plan decision);
  whether a partner is itself a controller or recipient is a counsel question.
- **Data actually stored** (the privacy page must list exactly this; plan Task 21 tests it): phone, name, optional email,
  wallet and payment records, charging history (which station and when), IP address and device logs. Customer
  coordinates are used for the nearby-search query and are **not stored** (plan decision).
- **Recipients/processors** to name: NexPay (payments), the SMS provider for OTP, the hosting provider, the hotel
  partner (masked data). Retention periods are an owner decision that has not been made.
- **Hosting location matters.** If production runs outside Rwanda (including a foreign cloud), the NCSA's authorization
  to store outside Rwanda applies. This must be decided before choosing a host.
- **Operational duties to build or document:** a breach runbook with the 48-hour clock (`docs/security.md`, Task 26), a
  30-day access/erasure request process (not yet in the plan; see risks), and the registration itself (a business task).

## 2. RURA: licensing of EV charging

This section is from the primary text [S1]. It is **new**: the regulation is dated 29/06/2026, so older commentary on
whether EV charging is licensed may predate it.

### 2.1 What the regulation says

| Topic | Provision | Status |
|---|---|---|
| Instrument and basis | Regulations No 011/ENERGY/RURA/2026 of 29/06/2026; issued under Law Nº 09/2013 (establishing RURA) and Law N°52/2018 modifying Law Nº21/2011 governing electricity; in force on signature (Article 39) | confirmed |
| Who needs a licence | Operation of public EV charging stations; of **public EV charging points on private properties**; of charging battery swapping stations, "when operated on a commercial basis or under a paid service model", **before** operation, **per site** (Article 4) | confirmed |
| Does Dove fall in? | "Public EV Charging Point on Private Property" means a unit or limited number of units on privately owned premises, "including ... hotels", "accessible to the general public on a commercial or pay-per-use basis" where charging is not the principal business there (Article 2(s)). Private-use infrastructure "exclusively for non-commercial use ... not accessible to the general public" needs no licence, only utility notification (Articles 5, 15). **Dove with QR top-up and pay-per-kWh fits Article 2(s)** unless access is limited to the hotel's own users and charging is non-commercial. This is my reading, not a ruling. | confirmed (text); unverified (classification) |
| Who is the licensee | The text says "license holder" and "operator" and asks for a business registration certificate and an occupation permit (Articles 10, 12). **Whether Enebula or the hotel must hold the licence is not stated.** | unverified |
| Process | Construction permit or non-objection (City of Kigali or district) -> occupation permit -> operating licence from RURA through its online platform (Articles 7, 8, 12; Annexes IV, V). Documents include land title or lease, trade registration certificate (RDB), grid connection approval (REG/EUCL), equipment type approval or conformity certificate (RSB) | confirmed |
| Fees | no application or licence fee for now, which RURA may introduce later (Article 18(1)); licensees pay the regulatory fee levied on annual turnover per a Board decision (Article 18(2)) - rate not found | confirmed (waiver); unverified (turnover fee rate) |
| Validity | 5 years; the licence ceases if operations do not start within 6 months of issue; renewal application at least 180 days before expiry; transfer needs RURA's prior written approval (Articles 19, 20, 21) | confirmed |
| Remote monitoring | "All public EV charging stations and charging battery swapping stations must be equipped with smart charging capabilities" including load balancing, remote monitoring and operational control (Article 23). The article names public stations and swap stations, not points on private property | confirmed (text); unverified (applies to Dove) |
| Incident reporting | any incident affecting service delivery: a flash report to RURA within **1 hour**; where downtime exceeds 1 hour, a detailed report within **48 hours** (Article 25(8)). Keep sales and operating records and file reports as prescribed (Article 25(2), (3)) | confirmed |
| Quality of service | minimum charger uptime 97 % around the clock; maximum repair time 24 hours; customer complaints resolved within 24 hours unless technical investigation is needed (Article 26) | confirmed |
| Tariffs | must be "fair, transparent, non-discriminatory and reflective of market conditions and operational costs"; licensees must "clearly display applicable tariffs, fees, charging conditions, and payment terms at all charging ... facilities"; provide "accurate billing information and transaction records to customers" and a billing-dispute mechanism; RURA monitors pricing and may issue directives (Article 27). No price cap found | confirmed |
| Complaints | an accessible complaints mechanism with records, escalation to RURA (Article 28) | confirmed |
| Exit | a surrender needs 180 days' notice and a plan covering "the settlement of customer credits" (Article 34) - relevant to wallet balances | confirmed |
| Fines | RWF 1,000,000 for operating without the licence, for converting a free station to paid without a licence, for extending capacity or relocating without approval, and for ceasing without 6 months' notice (Article 36) | confirmed |
| Transition | existing operators "must comply ... within a period not exceeding twelve (12) months from the effective date" (Article 37). From 29/06/2026 that is by about 29 June 2027 (my arithmetic) | confirmed (text); unverified (date) |
| Metering | for points on private property, "energy measurement and billing systems must use minimum class 1 (≤ ±1% error) meters and comply with legal metrology laws. Meters must be certified, tamper-proof, and recalibrated periodically at least every five (5) years" (Annex II; same in Annex I) | confirmed |
| Communications | connectors, communication protocols and interoperability must follow "standards adopted by Rwanda Standards Board" (Annex I). **The text does not mention OCPP** | confirmed |
| Electricity billing | points on private premises are billed "in accordance with the applicable electricity billing arrangement of the premises" (Article 11(1)) | confirmed |

### 2.2 Electricity resale

The regulation licenses the **service** of EV charging. It contains no separate rule on reselling electricity and no
price cap [S1]. Whether an additional RURA electricity-trade licence is needed for an EV charging operator is
**unverified**: a RURA licensing portal listing for "License for Electricity Domestic Trade" appeared in search
results, but the page could not be opened and its applicability to EV charging is unknown. Ask RURA in writing.

## 3. Electricity tariffs (RURA, billed by REG/EUCL)

From RURA's public notice, effective **1 October 2025**, tariffs in Frw/kWh **VAT exclusive** [S2, confirmed]:

| Category | Frw/kWh |
|---|---|
| Hotels, annual consumption under 660,000 kWh | 239 |
| Non-residential customers | 355 (0 to 100 kWh a month), 376 (above 100 kWh) |
| Large industries, which the notice defines to include "Public Electric Charging Infrastructure" | 110 |
| Large industries without a smart meter (prepaid flat rate) | 124 |
| Large industries with a smart meter: maximum-demand charge | 7,184 per kVA a month at peak (6:00 PM to 10:59 PM), 2,004 shoulder (8:00 AM to 5:59 PM), 0 off-peak, plus the 110 energy charge |

The notice also says the new tariff framework "promotes investment in green infrastructure, including e-mobility
charging stations" [S2]. The notice is issued under Law N° 09/2013. I could not open REG's own tariff PDF (HTTP 404),
and found no standalone EV tariff document.

**Consequences for Enebula's default "buy" price of 150 RWF/kWh** (the figure main labels "REG tariff", and the plan
default):

- Under main's formula the hotel is reimbursed `kWh x 150 x 1.18` = 177 RWF/kWh.
- A hotel on the 239 tariff pays 239 x 1.18 = about 282 RWF/kWh including VAT, so 177 under-reimburses it.
- A connection billed as public EV charging infrastructure pays 110 (about 130 with VAT) or 124 flat (about 146 with VAT).
- Which category applies to Dove's charger circuit is **unverified**; it depends on the connection and meter, and the
  notice does not define when a site counts as public charging infrastructure.
- 150 therefore matches no published category. Treat it as an owner-confirmed commercial default and take the real
  number from the hotel's EUCL invoice. The buy price is data (`tariff_versions`, `partner_agreements`), never code.

A search result said RURA adjusts electricity tariffs quarterly; I could not confirm it (unverified), so versioned
tariffs with `valid_from` are the safe design.

## 4. RRA: VAT and receipts

### 4.1 VAT

| Claim | Status | Source |
|---|---|---|
| Standard VAT rate is **18 %** on "all other taxable goods and services supplied in Rwanda or imported"; some goods and services are zero-rated or exempt | confirmed | S11 |
| Mandatory registration if turnover exceeded RWF 20,000,000 in the previous fiscal year or RWF 5,000,000 in the previous quarter (register within 7 days of period end); voluntary registration is allowed below the threshold | confirmed | S11 |
| The tax point is the earliest of: invoice date, **date payment is made including partial payment**, delivery of goods or service, and others | confirmed | S11 |
| VAT is declared quarterly (turnover under RWF 200,000,000, within 15 days of quarter end) or monthly | confirmed | S11 |
| VAT law is Law Nº 049/2023 of 05/09/2023, amended by Law Nº 009/2025 of 27/05/2025 (Official Gazette Special of 29/05/2025), which restates the exempt goods and services (Article 8 of the VAT law) and exempts imported pure electric motor vehicles, relevant batteries and their electric charging station equipment until 30 June 2028 (paragraph 3(c)) | confirmed | S12 |
| The leaflet separately lists locally assembled electric vehicles, batteries and their charging station equipment as zero-rated | confirmed | S11 |
| RURA tariffs are stated "VAT Exclusive", implying VAT is added to electricity | confirmed | S2 |
| VAT status of the **charging service itself** (standard-rated, exempt or zero-rated) | unverified | - |
| Whether Enebula (or the hotel) is VAT-registered | unverified | - |

The VAT exemptions above cover **equipment** (imports of chargers), not the sale of charging. The plan treats the
tariff as 18 % VAT-inclusive, "to confirm with the accountant"; that remains open.

### 4.2 EBM / electronic invoicing

| Claim | Status | Source |
|---|---|---|
| "Every registered taxpayer should issue EBM invoice to buyer for every sale transaction"; every person who carries out any taxable activity, VAT-registered or not, must use EBM to issue tax invoices; not issuing one is a tax crime | confirmed | S13 |
| RRA fines: for selling without an EBM invoice, ten times the evaded VAT (200,000 Frw for non-VAT-registered, doubled on repeat); other EBM obligation failures 200,000 Frw, 400,000 on repeat; other measures include closure for 30 days | confirmed (RRA page) | S13 |
| Systems RRA lists: EBM 2.1 for Windows and Android, an Online EBM, and VSDC | confirmed | S13 |
| Legal basis is Law N° 020/2023 of 31/03/2023 on tax procedures (Article 17 duty; fines in Articles 84, 88, 89); the page notes RRA's 200,000 figure for non-VAT sellers conflicts with Article 84, which it quotes as "two times the value of the transaction" | reported | S14 |
| Ministerial Order N° 006/26/10/TC of 24/09/2026, gazetted 25/09/2026 and in force on publication, sets the rules for the certified system, repeals the 2013 order, and requires a minimum invoice content including seller TIN, buyer identification and phone, ascending serial numbers, items, rates, total and payment means (Article 6) | reported | S14, S15 |
| Businesses with their own invoicing software integrate through a VSDC (REST/JSON API, v1.0.5) after RRA certification; the order requires ERP integration "in a prescribed manner determined by the tax administration", which RRA had **not published** as of mid-November 2026 | reported | S14, S15 |

**Consequence:** Task 17's receipt (`ENB-<year>-<6 digits>`, with a VAT line and a "Prepaid wallet" payment reference)
is a customer **payment receipt**, not a fiscal EBM invoice. If Enebula must issue EBM invoices for charging
sales, the platform needs a certified VSDC integration, which is not in this stretch (`docs/06-roadmap.md`).
Until the accountant decides, label the receipt as a payment receipt, and **do not print a VAT amount unless the
issuer is VAT-registered** (my inference). Also unresolved: whether VAT arises when the customer **tops up**
(the tax point includes the date payment is made) or when the session consumes the credit.

## 5. Standards bodies: RSB

| Claim | Status | Source |
|---|---|---|
| RURA says technical specifications, connectors, communication protocols and interoperability follow "standards adopted by Rwanda Standards Board" | confirmed | S1 |
| RSB has circulated EV-related **drafts**, not adopted standards: DRS OIML G 22:2022 "Guide for Electric Vehicle Supply Equipment (EVSE)" (RSB/TC 46) and IEEE drafts (comments 27/02/2025 to 27/04/2025); then six drafts including ISO/PAS 15118-23, ISO 15118-21, IEEE 2030.5-2018 and IEEE P2030.13 (RSB/TC 49, comments 02/07/2026 to 02/09/2026) | confirmed (that the drafts exist) | S16, S17 |
| A final Rwandan standard for EV charger connectors or protocols (IEC 61851, IEC 62196, GB/T, OCPP) | **unverified**: none found | - |
| RSB's legal metrology laboratory verifies single- and three-phase energy meters in classes 0.2, 0.5, 1 and 2; the page does not say who must have meters verified | confirmed (service); unverified (obligation) | S18 |
| The regulation needs an equipment type-approval or conformity certificate from RSB for the construction permit | confirmed | S1 |

## 6. Adjacent: the prepaid wallet and the National Bank of Rwanda

Not in the owner's list, but material. Enebula holds customer money in a prepaid wallet.

- BNR Regulation governing electronic money issuers (Gazette n° 38 Bis, 19/09/2022) defines e-money as monetary value
  that is electronically stored, issued against receipt of currency, a claim on its issuer, "accepted as a means of
  payment by persons other than the issuer", and redeemable into fiat or scriptural money (Article 2, item 11) [S19,
  confirmed]. It does not apply to payment instruments usable "only in the premises used by the issuer" (Article 3) [S19].
- Payment service providers are licensed by BNR under Law No 061/2021 of 14/10/2021 (Gazette n° 41 Bis, 01/11/2021) [S20,
  title page, contents and licensing references read].
- **Unverified:** whether the Enebula wallet is e-money. It is stored value paid for in RWF and a claim on Enebula;
  it is accepted only for Enebula charging, but that happens on partner premises, and the plan includes refunds and
  ops adjustments (a redemption path). Keep wallet use closed-loop, avoid a general cash-out, and obtain a written
  opinion from counsel or BNR before launch.

## 7. Requirements that become product work

| Requirement | Source | Where handled |
|---|---|---|
| Public Terms and Privacy pages in en/rw/fr, last-updated date, naming Law N° 058/2021 and the NCSA | owner preference; S3, S4 | Task 21 |
| Register as controller; decide hosting location; authorization to store/transfer outside Rwanda if needed | S4, S5, S7 | business action before launch |
| 48-hour breach clock and breach register | S5 (articles), S8-S10 (48 h) | `docs/security.md` (Task 26); no breach register table yet |
| Access, rectification, portability and erasure requests within 30 days | S6 | **gap**: no admin tool in the first stretch |
| Display tariff at the facility; show tariff in the app | S1 Art. 27 | station page (Task 22); QR sticker and signage text to confirm |
| Accurate billing information and records to customers | S1 Art. 27 | receipts (Task 17) |
| Complaint intake with 24-hour target and records | S1 Arts. 26, 28 | **gap**: roadmap |
| Incident flash report within 1 hour and 48-hour detailed report; 97 % uptime figure | S1 Arts. 25, 26 | **gap**: alerts exist (Task 15); reporting is roadmap |
| Certified class 1 billing meter; meter calibration every 5 years | S1 Annexes I, II | hardware question U12 in `docs/02` |
| Fiscal EBM invoice integration | S13-S15 | roadmap, accountant decision |

## Unknowns and risks

All of these are `unverified` unless a source is named.

- **Law text not read.** The gazette PDF was inaccessible. The 48-hour breach deadline, the penalty figures, the
  transition dates and several article numbers (50, 53) rest on law-firm notes and the NCSA's FAQ headings. Obtain the
  gazette text from the Official Gazette or the NCSA and check Articles 17, 29, 43 to 45, 48 to 50, 52 and 53.
- **Who holds the RURA licence** (Enebula or Dove Hotel), whether Dove's access model counts as public, and whether
  Article 23's smart-charging duty reaches private-property points. Ask RURA in writing; the 12-month transition
  ends about 29 June 2027 if Dove already charges for energy.
- **Electricity-trade licence.** Whether an electricity resale licence is also required is unknown.
- **Turnover regulatory fee** under Article 18(2): the rate was not found.
- **Tariff category for Dove's circuit** (hotel 239, public charging 110 or 124, or other) and whether Dove's
  chargers are separately metered; the 150 RWF/kWh default matches none of them.
- **VAT:** VAT status of the charging service, Enebula's registration, and whether the tax point arises on top-up.
- **EBM:** whether Enebula must issue EBM invoices, VSDC certification effort, and the unpublished ERP integration
  procedure. The cited law and order numbers are secondary.
- **Wallet as e-money** under BNR rules (section 6).
- **Retention periods, DPO appointment, data-protection impact assessment** requirements for a small operator.
- **Children:** Hogan Lovells reports guardian consent under 16; the app should require users to be adults. Not confirmed.
- **Regulatory churn.** The RURA regulation is five months old, the e-invoicing order less than three; a REG/RURA
  tariff review or new RRA procedure can change section 3 or 4 without notice. Re-check before launch.
