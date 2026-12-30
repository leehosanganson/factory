Feature: Finish a ticket by merging the reviewed work
  Background:
    Given a Factory that is ready for work
    And I am signed in

  @phone
  Scenario: Merging on GitHub finishes the ticket without another approval
    When I open the map ticket for review
    And I leave the comment "Check the legend too" unsent
    And Fern merges the reviewed change on GitHub
    Then the ticket is done
    And the open ticket says it was updated just now
    And I see who merged the change and when instead of Approve
    And my unsent comment still says "Check the legend too"

  @phone
  Scenario: The merged version includes work after the checks
    When I open the map ticket for review
    And Fern merges a later version on GitHub
    Then I see who merged the change and when instead of Approve
    And the ticket explains why I must review the later commits
    And I can still close the ticket myself

  Scenario: Both changes need to merge
    When I open the map ticket with one of two changes merged
    Then I see one merged pull request and one open pull request
    When Fern merges the other reviewed change on GitHub
    Then the ticket is done
    And both pull requests say Merged
    When I return to Factory in a fresh view
    Then the Board shows "Keep the map in view" under "Done"
