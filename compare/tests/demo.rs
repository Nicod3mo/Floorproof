//! The bundled demo store (`server/demo`) yields exactly the three seeded findings:
//! RACK-02 missing, TABLE-02 added and PED-01 moved 1.20 m. Every other fixture carries
//! survey noise below the 0.25 m threshold; SHELF-04 comes closest at 0.24 m.

mod common;

use common::{demo_request, demo_text, finding, finding_ids};
use floorproof_compare::{
    Counts, Displacement, FindingKind, Item, Manifest, Report, compare, compare_json,
};

fn demo_manifest(name: &str) -> Manifest {
    serde_json::from_str(&demo_text(name))
        .unwrap_or_else(|err| panic!("{name} is not a valid manifest: {err}"))
}

fn demo_report() -> Report {
    compare_json(demo_request().as_bytes()).expect("the demo pair compares")
}

fn demo_item<'a>(manifest: &'a Manifest, id: &str) -> &'a Item {
    manifest
        .items
        .iter()
        .find(|item| item.id == id)
        .unwrap_or_else(|| panic!("{id} is not in the manifest"))
}

#[test]
fn the_only_findings_are_the_three_seeded_ones() {
    let report = demo_report();
    assert_eq!(
        finding_ids(&report),
        ["missing:RACK-02", "added:TABLE-02", "moved:PED-01"]
    );
}

#[test]
fn counts_match_the_demo_store() {
    assert_eq!(
        demo_report().counts,
        Counts {
            planned: 14,
            observed: 14,
            missing: 1,
            added: 1,
            moved: 1,
            unchanged: 12,
        }
    );
}

#[test]
fn rack_02_is_missing() {
    let report = demo_report();
    let rack = finding(&report, "missing:RACK-02");
    assert_eq!(rack.kind, FindingKind::Missing);
    assert_eq!(rack.fixture_id, "RACK-02");
    assert_eq!(rack.fixture_type, "rack");
    let planned = rack.planned.as_ref().expect("the planned rack is echoed");
    assert_eq!((planned.position.x, planned.position.z), (2.4, 4.8));
    assert_eq!(rack.observed, None);
    assert_eq!(
        (rack.displacement_m, rack.dx_m, rack.dz_m),
        (None, None, None)
    );
}

#[test]
fn table_02_is_added() {
    let report = demo_report();
    let table = finding(&report, "added:TABLE-02");
    assert_eq!(table.kind, FindingKind::Added);
    assert_eq!(table.fixture_id, "TABLE-02");
    assert_eq!(table.fixture_type, "table");
    assert_eq!(table.planned, None);
    let observed = table
        .observed
        .as_ref()
        .expect("the observed table is echoed");
    assert_eq!((observed.position.x, observed.position.z), (8.6, 4.4));
    assert_eq!(
        (table.displacement_m, table.dx_m, table.dz_m),
        (None, None, None)
    );
}

#[test]
fn pedestal_moved_exactly_1_20_m() {
    let report = demo_report();
    let pedestal = finding(&report, "moved:PED-01");
    assert_eq!(pedestal.kind, FindingKind::Moved);
    assert_eq!(pedestal.fixture_type, "pedestal");
    // In f64 the raw distance is 1.1999999999999997 m; to the micrometre it is 1.2 m.
    assert_eq!(pedestal.displacement_m, Some(1.2));
    assert_eq!(pedestal.dx_m, Some(0.72));
    assert_eq!(pedestal.dz_m, Some(0.96));
    let planned = pedestal
        .planned
        .as_ref()
        .expect("the planned pedestal is echoed");
    let observed = pedestal
        .observed
        .as_ref()
        .expect("the observed pedestal is echoed");
    assert_eq!((planned.position.x, planned.position.z), (6.4, 5.4));
    assert_eq!((observed.position.x, observed.position.z), (7.12, 6.36));
    assert_eq!(planned.color, "#e63946");
}

#[test]
fn shelf_04_is_off_by_0_24_m_and_is_not_a_finding() {
    let planned = demo_manifest("planned.json");
    let observed = demo_manifest("observed.json");
    let displacement = Displacement::between(
        demo_item(&planned, "SHELF-04").position,
        demo_item(&observed, "SHELF-04").position,
    );
    assert_eq!(displacement.distance_um, 240_000);
    assert!(!displacement.is_move());
    assert!(
        demo_report()
            .findings
            .iter()
            .all(|f| f.fixture_id != "SHELF-04")
    );
}

#[test]
fn every_other_fixture_stays_within_the_threshold() {
    let planned = demo_manifest("planned.json");
    let observed = demo_manifest("observed.json");
    let mut within = Vec::new();
    for planned_item in &planned.items {
        let Some(observed_item) = observed.items.iter().find(|o| o.id == planned_item.id) else {
            continue;
        };
        let displacement = Displacement::between(planned_item.position, observed_item.position);
        if planned_item.id == "PED-01" {
            assert_eq!(displacement.distance_um, 1_200_000);
        } else {
            assert!(
                !displacement.is_move(),
                "{} moved {} µm",
                planned_item.id,
                displacement.distance_um
            );
            within.push(planned_item.id.as_str());
        }
    }
    assert_eq!(within.len(), 12, "unchanged fixtures: {within:?}");
}

#[test]
fn counts_add_up() {
    let counts = demo_report().counts;
    assert_eq!(
        counts.planned,
        counts.missing + counts.moved + counts.unchanged
    );
    assert_eq!(
        counts.observed,
        counts.added + counts.moved + counts.unchanged
    );
}

#[test]
fn findings_echo_the_manifest_items() {
    let planned = demo_manifest("planned.json");
    let observed = demo_manifest("observed.json");
    let report = demo_report();
    let pedestal = finding(&report, "moved:PED-01");
    assert_eq!(
        pedestal.planned.as_ref(),
        Some(demo_item(&planned, "PED-01"))
    );
    assert_eq!(
        pedestal.observed.as_ref(),
        Some(demo_item(&observed, "PED-01"))
    );
    let rack = finding(&report, "missing:RACK-02");
    assert_eq!(rack.planned.as_ref(), Some(demo_item(&planned, "RACK-02")));
    let table = finding(&report, "added:TABLE-02");
    assert_eq!(
        table.observed.as_ref(),
        Some(demo_item(&observed, "TABLE-02"))
    );
}

#[test]
fn report_names_the_frame_and_threshold() {
    let report = demo_report();
    assert_eq!(report.frame, "floorproof-demo-boutique");
    assert_eq!(report.threshold_m, 0.25);
}

#[test]
fn typed_api_and_json_request_agree() {
    let report = compare(
        &demo_manifest("planned.json"),
        &demo_manifest("observed.json"),
    )
    .expect("the demo manifests compare");
    assert_eq!(report, demo_report());
}

#[test]
fn observed_demo_is_labelled_as_a_synthetic_survey() {
    let observed = demo_manifest("observed.json");
    assert!(
        observed.label.starts_with("Synthetic survey"),
        "label: {:?}",
        observed.label
    );
    assert_eq!(observed.source, "synthetic-survey");
    let planned = demo_manifest("planned.json");
    assert_eq!(planned.label, "Planned reset");
    assert_eq!(planned.source, "plan");
}
