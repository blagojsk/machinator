## Purpose

The service catalog lets an operator deploy common services with one click from a library of compose
templates, matching the breadth other platforms are known for.

## ADDED Requirements

### Requirement: One-click deployment from a compose template

The system SHALL let an operator deploy a service from the catalog with one click, using a compose template
that defines the service.

#### Scenario: Operator deploys a catalog service

- **WHEN** an operator selects a service from the catalog
- **THEN** the system deploys it from that service's compose template

### Requirement: Catalog breadth

The catalog SHALL offer the breadth of one-click services the incumbent platforms are known for.

#### Scenario: Operator browses the catalog

- **WHEN** an operator browses the catalog
- **THEN** the catalog offers one-click services at a breadth comparable to the incumbent platforms
