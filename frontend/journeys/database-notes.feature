Feature: Notes that Factory keeps itself
  The notes of a project can live in Factory's database. Writing works there as everywhere, and nothing is lost when a
  note gets another name or is removed while somebody has it open.

  Background:
    Given an agent ready to queue work
    And I am signed in

  @issue-981 @tripNotes
  Scenario: Write in a note kept in the database
    Given the trip notes are in the database
    When I open the trip note "Packing list"
    And I add the line "Pack two maps."
    And I reload the page
    Then the note says "Bring a raincoat."
    And the note says "Pack two maps."

  @issue-981 @tripNotes
  Scenario: Keep the text of an open note that is renamed or removed
    Given the agent updated the trip notes
    And the trip notes "Campsite" and "Bus times" are open in two more tabs
    When I open the trip review
    And I compare the packing lists
    And I choose the agent’s version
    And I press "Confirm"
    Then the tab with "Campsite" goes on as "Base camp"
    And the tab with "Bus times" says that the note is gone and keeps its text
