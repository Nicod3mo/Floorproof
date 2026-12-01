//! The movement rule: a fixture moved when its horizontal (x–z) displacement is strictly
//! greater than 0.25 m, measured after rounding to whole micrometres. Height, type,
//! dimension and colour changes never count.

mod common;

use common::{compare_both, item, manifest};
use floorproof_compare::{
    Dimensions, Displacement, MOVE_THRESHOLD_M, MOVE_THRESHOLD_UM, Position, Report,
};
use glam::DVec2;

/// Compares one fixture placed at `from` in the plan and at `to` in the survey, as (x, z).
fn compare_move(from: (f64, f64), to: (f64, f64)) -> Report {
    compare_both(
        &manifest(vec![item("FIX-01", from.0, from.1)]),
        &manifest(vec![item("FIX-01", to.0, to.1)]),
    )
    .expect("both manifests are valid")
}

/// The floor distance as plain f64 arithmetic, before rounding to micrometres.
fn raw_distance(from: (f64, f64), to: (f64, f64)) -> f64 {
    DVec2::new(to.0 - from.0, to.1 - from.1).length()
}

fn floor_position((x, z): (f64, f64)) -> Position {
    Position { x, y: 0.0, z }
}

#[track_caller]
fn assert_not_moved(report: &Report) {
    assert!(
        report.findings.is_empty(),
        "unexpected findings: {:?}",
        report.findings
    );
    assert_eq!(report.counts.unchanged, 1);
    assert_eq!(report.counts.moved, 0);
}

#[track_caller]
fn assert_moved(report: &Report, displacement_m: f64) {
    assert_eq!(report.findings.len(), 1, "findings: {:?}", report.findings);
    let finding = &report.findings[0];
    assert_eq!(finding.id, "moved:FIX-01");
    assert_eq!(finding.displacement_m, Some(displacement_m));
    assert_eq!(report.counts.moved, 1);
    assert_eq!(report.counts.unchanged, 0);
}

#[test]
fn threshold_is_0_25_m() {
    assert_eq!(MOVE_THRESHOLD_M, 0.25);
    assert_eq!(MOVE_THRESHOLD_UM, 250_000);
    assert_eq!(compare_move((0.0, 0.0), (0.0, 0.0)).threshold_m, 0.25);
}

#[test]
fn exactly_0_25_m_is_not_a_move() {
    assert_not_moved(&compare_move((0.0, 0.0), (0.25, 0.0)));
    assert_not_moved(&compare_move((5.0, 5.0), (4.75, 5.0)));
    assert_not_moved(&compare_move((5.0, 5.0), (5.0, 5.25)));
    assert_not_moved(&compare_move((5.0, 5.0), (5.0, 4.75)));
}

#[test]
fn just_over_0_25_m_is_a_move() {
    assert_moved(&compare_move((1.0, 1.0), (1.2501, 1.0)), 0.2501);
    assert_moved(&compare_move((1.0, 1.0), (1.250001, 1.0)), 0.250001);
    assert_moved(&compare_move((1.0, 1.0), (1.0, 0.749999)), 0.250001);
}

#[test]
fn diagonal_of_0_15_by_0_20_m_is_0_25_m_despite_float_noise() {
    // A 0.15 m by 0.20 m diagonal is exactly 0.25 m (a 3-4-5 triangle).
    let (from, to) = ((3.1, 4.7), (3.25, 4.9));
    // At these coordinates plain f64 arithmetic measures a hair over 0.25 m...
    assert!(raw_distance(from, to) > 0.25);
    // ...but to the micrometre it is 0.25 m, so the fixture did not move.
    let displacement = Displacement::between(floor_position(from), floor_position(to));
    assert_eq!(
        displacement,
        Displacement {
            distance_um: 250_000,
            dx_um: 150_000,
            dz_um: 200_000
        }
    );
    assert_not_moved(&compare_move(from, to));

    // Noise in the other direction changes nothing either.
    let (from, to) = ((6.4, 5.4), (6.55, 5.6));
    assert!(raw_distance(from, to) < 0.25);
    assert_not_moved(&compare_move(from, to));
}

#[test]
fn axis_aligned_0_25_m_with_float_noise_is_not_a_move() {
    for (from, to) in [((0.3, 2.0), (0.55, 2.0)), ((3.0, 0.3), (3.0, 0.55))] {
        assert!(raw_distance(from, to) > 0.25, "{from:?} -> {to:?}");
        assert_not_moved(&compare_move(from, to));
    }
}

#[test]
fn displacement_is_measured_to_the_micrometre() {
    // 0.4 µm past the threshold rounds back to 0.25 m; 0.6 µm rounds up to 0.250001 m.
    assert_not_moved(&compare_move((0.0, 0.0), (0.2500004, 0.0)));
    assert_moved(&compare_move((0.0, 0.0), (0.2500006, 0.0)), 0.250001);
}

#[test]
fn vertical_change_alone_is_not_a_move() {
    let planned = item("FIX-01", 2.0, 3.0);
    let mut observed = planned.clone();
    observed.position.y = 1.0;
    let report = compare_both(&manifest(vec![planned]), &manifest(vec![observed]))
        .expect("both manifests are valid");
    assert_not_moved(&report);
}

#[test]
fn type_colour_and_dimension_changes_alone_are_not_findings() {
    let planned = item("FIX-01", 2.0, 3.0);
    let mut observed = planned.clone();
    observed.fixture_type = "pedestal".to_owned();
    observed.color = "#000000".to_owned();
    observed.dimensions = Dimensions {
        width: 0.5,
        depth: 2.0,
        height: 3.0,
    };
    let report = compare_both(&manifest(vec![planned]), &manifest(vec![observed]))
        .expect("both manifests are valid");
    assert_not_moved(&report);
}

#[test]
fn moves_report_signed_deltas() {
    let report = compare_move((5.0, 5.0), (4.4, 4.2));
    let finding = &report.findings[0];
    assert_eq!(finding.displacement_m, Some(1.0));
    assert_eq!(finding.dx_m, Some(-0.6));
    assert_eq!(finding.dz_m, Some(-0.8));
}

#[test]
fn findings_are_ordered_by_kind_then_fixture_id() {
    let planned = manifest(vec![
        item("b-moved", 0.0, 0.0),
        item("B-missing", 1.0, 0.0),
        item("a-moved", 2.0, 0.0),
        item("A-missing", 3.0, 0.0),
        item("same", 4.0, 0.0),
    ]);
    let observed = manifest(vec![
        item("same", 4.1, 0.0),
        item("Z-added", 9.0, 9.0),
        item("a-moved", 2.0, 1.0),
        item("b-moved", 0.0, 1.0),
        item("A-added", 8.0, 8.0),
    ]);
    let report = compare_both(&planned, &observed).expect("both manifests are valid");
    // Byte order puts upper case before lower case.
    assert_eq!(
        common::finding_ids(&report),
        [
            "missing:A-missing",
            "missing:B-missing",
            "added:A-added",
            "added:Z-added",
            "moved:a-moved",
            "moved:b-moved",
        ]
    );
    assert_eq!(report.counts.unchanged, 1);
}
