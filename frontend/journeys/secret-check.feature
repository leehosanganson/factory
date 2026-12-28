Feature: Check for secrets before sending work

  @refused
  Scenario: Send a sample secret only after checking where it is
    Given a Factory that is ready for work
    And I am signed in
    When I ask for "Prepare the sample settings"
    Then Factory stops the work and names the file and line of the sample secret
    When I press "Send anyway"
    And I confirm sending the sample to GitLab
    Then GitLab refuses the first attempt
