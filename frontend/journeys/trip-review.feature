Feature: Review changes to database notes
  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the agent updated the trip notes

  @phone @issue-981 @tripNotes
  Scenario: Pack for the walk
    When I open the trip review
    And I keep the note about bus times
    And I compare the packing lists
    And I choose the agent’s version
    Then I confirm and the notes are saved

  @issue-981 @tripNotes
  Scenario: Finish reviewing after a restart
    When I open the trip review
    And I keep the note about bus times
    And I compare the packing lists
    And I choose the agent’s version
    And the Controller restarts during review
    Then I confirm and the notes are saved
