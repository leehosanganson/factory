Feature: Join through the team's service

  @oidc @phone
  Scenario: Sign in with the team's service
    Given I am signed in
    When I open Users
    And I let everyone in the "Design" group join through the team service
    And I sign out
    And I press "Continue with Authentik"
    Then I see the Board
    When I open Users
    Then I read "Nina Park"
