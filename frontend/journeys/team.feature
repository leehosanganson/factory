Feature: A teammate joins
  Joining takes one link. The new teammate sees the shared work at once.

  Scenario: Open an invite link and find the shared project
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"
    When I invite "sam"
    And "sam" opens the link and chooses a password
    Then "sam" sees the Board
    And "sam" can open the project "Garden"
