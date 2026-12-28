Feature: Work survives a failed run and a refused push

  @refused
  Scenario: Keep both versions and send the finished one again
    Given a Factory that is ready for work
    And I am signed in
    When I ask for "Draft the menu and stop"
    Then I can download the work from the failed run
    When I open the Board
    And I ask for "Write three ideas"
    Then I can download the work that GitLab refused
    When I press "Try again"
    Then I see that GitLab refused the same work twice
    And I can restore the same files after losing the workspace
